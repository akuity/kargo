package freight_db_migration_slow

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/e2e-framework/klient/k8s"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/pkg/features"

	"github.com/akuity/kargo/hack/test/e2e/framework/envfuncs"
	"github.com/akuity/kargo/hack/test/e2e/framework/freightmigration"
	"github.com/akuity/kargo/hack/test/e2e/framework/utils"
	"github.com/akuity/kargo/pkg/x/client/generated"
)

//go:embed testdata/*
var fixtures embed.FS

// Local ports the Kargo API is forwarded to before and after the upgrade.
// Port-forwards are never stopped, so they must be distinct.
const (
	fromPort = 3001
	toPort   = 3002
)

const (
	// writerKey holds the freightWriter running during the upgrade.
	writerKey envfuncs.ContextKey = "freight_writer"
	// heldBackFileKey holds the file with the resources held back from the
	// upgrade.
	heldBackFileKey envfuncs.ContextKey = "held_back_resources_file"
	// webhooksPodsKey holds the webhooks server pods of the old version.
	webhooksPodsKey envfuncs.ContextKey = "old_webhooks_pods"
	// prodGits1FreightKey holds the gits1 Freight promoted to prod per
	// project by buildFreightState.
	prodGits1FreightKey envfuncs.ContextKey = "prod_gits1_freight"

	// apiPodPrefix is the name prefix of the Kargo API pods.
	apiPodPrefix = "kargo-api-"
	// webhooksServer is the name of the webhooks server Deployment, also the
	// name prefix of its pods.
	webhooksServer = "kargo-webhooks-server"
	// fieldManager applies the resources held back from the upgrade.
	fieldManager = "kargo-e2e"
	// localImageTag is the tag of the locally built image of LocalKargoChart.
	localImageTag = "dev"
)

// feature upgrades Kargo from the released version set in the test env to the
// local chart like suites/freight_db_migration, but holds back the binding of
// the policy blocking Freight writes via the Kubernetes API and the webhooks
// server Deployment for a while: the new API server waits for the binding
// before migrating Freight, so the old API server keeps serving, and the old
// webhooks server keeps admitting Freight writes. Freight is written and
// promoted through the old version meanwhile, and every write which succeeded
// must be migrated.
func feature() features.Feature {
	feature := features.New("freight DB migration with writes during upgrade")
	freightmigration.AddSetup(feature, fromPort, fixtures)

	feature.Assess("build freight state on old version", buildFreightState)
	feature.Assess("capture freight before upgrade", freightmigration.CaptureFreight)
	feature.Assess("upgrade holding back webhooks server and binding", upgradeHoldingBack)
	feature.Assess("write freight to old version during upgrade", writeDuringUpgrade)
	feature.Assess("apply webhooks server and binding", applyHeldBack)
	feature.Assess("upgrade completes", completeUpgrade)
	feature.Assess("old pods are terminated", requireNoOldPods)
	feature.Assess("freight migration completes", freightmigration.WaitForMigration)
	feature.Assess("freight written during upgrade is migrated", checkWrites)
	feature.Assess("promotions created during upgrade succeed", checkPromotions)
	feature.Assess(
		"migrated freight is identical",
		freightmigration.CompareFreightWith(normalizeIgnoringProd),
	)
	feature.Assess("kargo resources settle after upgrade", freightmigration.RequireSettled)

	feature.Teardown(stopWriter)
	// Keep the state of failed tests for inspection, before the cluster is
	// destroyed
	feature.Teardown(freightmigration.DumpKargoOnFailure(utils.LocalKargoChart(toPort)))

	return feature.Feature()
}

// windowDuration returns how long Freight is written to the old version
// before Freight writes are blocked, set by context.slow_upgrade_window in
// the test env, e.g. "60s".
func windowDuration(ctx context.Context, t *testing.T) time.Duration {
	window, err := time.ParseDuration(utils.RequireEnvString(ctx, t, "context", "slow_upgrade_window"))
	require.NoError(t, err)
	return window
}

// upgradeHoldingBack upgrades to the local chart holding back the binding of
// the policy blocking Freight writes and the webhooks server Deployment, which
// keeps its old version, saving both for applyHeldBack. It does not wait: the
// new API server only becomes ready once Freight is migrated.
func upgradeHoldingBack(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	tempDir, ok := ctx.Value(envfuncs.TmpDirKey).(string)
	require.True(t, ok, "no temp dir")
	chart := utils.LocalKargoChart(toPort)

	// The old webhooks server must keep running as is during the window
	oldWebhooksPods := webhooksPods(ctx, t, cfg)
	require.NotEmpty(t, oldWebhooksPods, "no webhooks server running")

	previousFile := filepath.Join(tempDir, "previous-release.yaml")
	require.NoError(t, utils.SaveReleaseManifest(ctx, cfg, chart, previousFile))
	heldBackFile := filepath.Join(tempDir, "held-back.yaml")
	renderer, err := utils.NewDropResourcesPostRenderer(
		ctx,
		filepath.Join(tempDir, "helm-plugins"),
		heldBackFile,
		previousFile,
		"ValidatingAdmissionPolicyBinding/"+freightmigration.FreightWritesBinding,
		"Deployment/"+webhooksServer,
	)
	require.NoError(t, err)

	chart.NoWait = true
	chart.PostRenderer = renderer
	// The test values disable probes, which makes the new API server ready
	// while it waits for the binding, so the rolling update would replace the
	// old one during the window. Re-enable them like the chart default.
	chart.Set = append(chart.Set, "api.probes.enabled=true")
	require.NoError(t, envfuncs.InstallKargoRelease(ctx, cfg, chart))

	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	err = cfg.Client().Resources().Get(ctx, freightmigration.FreightWritesBinding, "", binding)
	require.True(t, apierrors.IsNotFound(err), "binding exists after upgrade: %v", err)

	// The window starts once the new API server waits for the binding
	require.Eventually(t, func() bool {
		pods := newAPIPods(ctx, t, cfg)
		return len(pods) > 0 && pods[0].Status.Phase == corev1.PodRunning
	}, freightmigration.Timeout, 2*time.Second, "new API server is not running")

	ctx = context.WithValue(ctx, webhooksPodsKey, oldWebhooksPods)
	return context.WithValue(ctx, heldBackFileKey, heldBackFile)
}

// writeDuringUpgrade writes Freight through the old version for the window
// and leaves the writer running until the upgrade completes.
func writeDuringUpgrade(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	// Clients of the old version, set up by freightmigration.AddSetup
	apiClient, ok := ctx.Value(utils.KargoCLIKey).(generated.APIClient)
	require.True(t, ok, "no Kargo API client")
	k8sClient, err := utils.NewKargoK8sClient(cfg)
	require.NoError(t, err)

	writer := newFreightWriter(apiClient, k8sClient, freightmigration.GitRepo(ctx, t))
	writer.start(ctx)
	ctx = context.WithValue(ctx, writerKey, writer)

	window := windowDuration(ctx, t)
	t.Logf("writing freight to the old version for %s", window)
	time.Sleep(window)

	_, stats := writer.results()
	logStats(t, "writes during the window", stats)
	require.Positive(t, succeeded(stats), "no freight written to the old version")

	// The old API server must still have been the one serving: the new one
	// does not get ready before the binding exists
	for _, pod := range newAPIPods(ctx, t, cfg) {
		require.False(t, podReady(pod), "new API server %q is ready before migration", pod.Name)
	}
	// The old webhooks server must still be the one admitting writes
	requireOldWebhooksPods(ctx, t, cfg)
	return ctx
}

// applyHeldBack ends the window by applying the resources held back from the
// upgrade together: the binding blocking Freight writes via the Kubernetes API,
// which lets the migration start, and the webhooks server Deployment of the new
// version. The writer keeps writing until the upgrade completes.
func applyHeldBack(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	heldBackFile, ok := ctx.Value(heldBackFileKey).(string)
	require.True(t, ok, "no held back resources file")
	// The old webhooks server kept running as is through the window
	requireOldWebhooksPods(ctx, t, cfg)

	data, err := os.ReadFile(heldBackFile)
	require.NoError(t, err)
	// Unstructured, so that only the fields of the manifests are applied
	reader := k8syaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	resources := cfg.Client().Resources()
	for {
		obj := &unstructured.Unstructured{}
		if err = reader.Decode(&obj.Object); errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		if len(obj.Object) == 0 {
			continue
		}
		manifest, err := json.Marshal(obj)
		require.NoError(t, err)
		// Server-side apply, taking over the fields helm owns
		require.NoError(t, resources.Patch(
			ctx,
			obj,
			k8s.Patch{PatchType: types.ApplyPatchType, Data: manifest},
			func(opts *metav1.PatchOptions) {
				opts.FieldManager = fieldManager
				opts.Force = new(true)
			},
		), "error applying %s %s", obj.GetKind(), obj.GetName())
		t.Logf("applied %s %s", obj.GetKind(), obj.GetName())
	}
	return ctx
}

// webhooksPods returns the names of the webhooks server pods, sorted.
func webhooksPods(ctx context.Context, t *testing.T, cfg *envconf.Config) []string {
	pods := &corev1.PodList{}
	require.NoError(t, cfg.Client().Resources(freightmigration.Namespace).List(ctx, pods))
	var names []string
	for _, pod := range pods.Items {
		if strings.HasPrefix(pod.Name, webhooksServer+"-") && pod.DeletionTimestamp == nil {
			names = append(names, pod.Name)
		}
	}
	slices.Sort(names)
	return names
}

// requireOldWebhooksPods checks that the webhooks server pods of the old
// version are the only ones and still run, never restarted.
func requireOldWebhooksPods(ctx context.Context, t *testing.T, cfg *envconf.Config) {
	oldPods, ok := ctx.Value(webhooksPodsKey).([]string)
	require.True(t, ok, "no old webhooks server pods")
	require.Equal(t, oldPods, webhooksPods(ctx, t, cfg), "webhooks server pods changed")
	for _, name := range oldPods {
		pod := &corev1.Pod{}
		require.NoError(t, cfg.Client().Resources().Get(ctx, name, freightmigration.Namespace, pod))
		require.Truef(t, podReady(*pod), "old webhooks server %q is not ready", name)
		for _, status := range pod.Status.ContainerStatuses {
			require.Zerof(t, status.RestartCount, "old webhooks server %q restarted", name)
		}
	}
}

// completeUpgrade waits for the new version to be rolled out and the old pods
// to be removed, stops the writer and connects to the new version.
func completeUpgrade(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	ctx = utils.WaitForKargoRollout(freightmigration.Namespace, freightmigration.Timeout)(ctx, t, cfg)
	ctx = utils.WaitForKargoPodsRemoved(
		freightmigration.Namespace,
		freightmigration.FromVersion(ctx, t),
		2*time.Minute,
	)(ctx, t, cfg)
	ctx = stopWriter(ctx, t, cfg)
	return utils.ConnectToKargo(utils.LocalKargoChart(toPort))(ctx, t, cfg)
}

func requireNoOldPods(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	return utils.RequireNoKargoPodsOf(
		freightmigration.Namespace,
		freightmigration.FromVersion(ctx, t),
	)(ctx, t, cfg)
}

// stopWriter stops the writer, if running, and logs its stats.
func stopWriter(ctx context.Context, t *testing.T, _ *envconf.Config) context.Context {
	writer, ok := ctx.Value(writerKey).(*freightWriter)
	if !ok || writer.cancel == nil {
		return ctx
	}
	writer.stop()
	writer.cancel = nil
	freight, stats := writer.results()
	t.Logf("freight created during upgrade: %d", len(freight))
	logStats(t, "writes during the upgrade", stats)
	return ctx
}

// checkWrites checks that every successful write of the writer is visible
// through the new version.
func checkWrites(ctx context.Context, t *testing.T, _ *envconf.Config) context.Context {
	writer, ok := ctx.Value(writerKey).(*freightWriter)
	require.True(t, ok, "no freight writer")
	freight, _ := writer.results()
	utils.DumpJSON(ctx, t, "freight-written-during-upgrade.json", toSnapshot(freight))

	for _, expected := range freight {
		t.Run(freightKey(expected.Project, expected.Name), func(t *testing.T) {
			migrated, err := utils.GetFreightObject(ctx, expected.Project, expected.Name)
			require.NoError(t, err)
			require.Equal(t, expected.Origin, migrated.Origin)
			require.Equal(t, expected.Commits, migrated.Commits)
			require.Equal(t, expected.Alias, migrated.Alias)
			for _, stage := range expected.Approved {
				require.Contains(t, migrated.Status.ApprovedFor, stage, "approval lost")
			}
			for _, stage := range expected.Verified {
				require.Contains(t, migrated.Status.VerifiedIn, stage, "verification lost")
			}
		})
	}
	return ctx
}

// newAPIPods returns the API server pods of the local version, oldest first.
func newAPIPods(ctx context.Context, t *testing.T, cfg *envconf.Config) []corev1.Pod {
	pods := &corev1.PodList{}
	require.NoError(t, cfg.Client().Resources(freightmigration.Namespace).List(ctx, pods))
	var apiPods []corev1.Pod
	for _, pod := range pods.Items {
		if !strings.HasPrefix(pod.Name, apiPodPrefix) {
			continue
		}
		if slices.ContainsFunc(pod.Spec.Containers, func(c corev1.Container) bool {
			return strings.HasSuffix(c.Image, ":"+localImageTag)
		}) {
			apiPods = append(apiPods, pod)
		}
	}
	slices.SortFunc(apiPods, func(a, b corev1.Pod) int {
		return a.CreationTimestamp.Compare(b.CreationTimestamp.Time)
	})
	return apiPods
}

func podReady(pod corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

// toSnapshot indexes the expected state of Freight by project and name for
// dumping.
func toSnapshot(freight []expectedFreight) map[string]map[string]expectedFreight {
	snapshot := map[string]map[string]expectedFreight{}
	for _, f := range freight {
		if snapshot[f.Project] == nil {
			snapshot[f.Project] = map[string]expectedFreight{}
		}
		snapshot[f.Project][f.Name] = f
	}
	return snapshot
}
