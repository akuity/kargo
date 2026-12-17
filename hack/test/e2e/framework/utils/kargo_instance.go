package utils

// Runtime helpers for tests managing their own Kargo installation, as opposed
// to the instance set up by env functions before tests run.

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/pkg/features"

	"github.com/akuity/kargo/hack/test/e2e/framework/envfuncs"
)

// KargoChart describes a Kargo Helm release installed by InstallKargo.
type KargoChart = envfuncs.KargoChart

// InstallKargo installs or upgrades Kargo with the given chart, logs in (as
// configured by `kargo_cli.kargo_login`), loads the Kargo config and sets up
// Kargo clients in the context. Use it again with another chart to upgrade.
//
// afterInstall functions run once helm returns, before connecting to the Kargo
// API, e.g. to wait for pods of a previous version to be removed.
func InstallKargo(chart KargoChart, afterInstall ...features.Func) features.Func {
	return func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
		if err := envfuncs.InstallKargoRelease(ctx, cfg, chart); err != nil {
			t.Fatalf("error installing kargo: %v", err)
		}
		for _, fn := range afterInstall {
			ctx = fn(ctx, t, cfg)
		}
		return ConnectToKargo(chart)(ctx, t, cfg)
	}
}

// ConnectToKargo connects to the Kargo API of the chart's release, logs in,
// loads the Kargo config and sets up Kargo clients in the context, replacing
// those of a previous installation. InstallKargo does it after installing; use
// it directly when installing Kargo by other means.
func ConnectToKargo(chart KargoChart) features.Func {
	return func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
		ctx, err := envfuncs.ConnectKargo(ctx, cfg, chart)
		if err != nil {
			t.Fatalf("error connecting to kargo: %v", err)
		}
		if ctx, err = envfuncs.KargoLogin(ctx, cfg); err != nil {
			t.Fatalf("error logging in to kargo: %v", err)
		}
		ctx = SetupKargoConfig(ctx, t, cfg)
		// Clients from a previous installation are cached in the context;
		// reset them so they are built from the config of this one.
		ctx = context.WithValue(ctx, KargoCLIKey, nil)
		ctx = context.WithValue(ctx, KargoCLIWatchKey, nil)
		return SetupKargoClients(ctx, t, cfg)
	}
}

// Paths of ReleasedKargoChart and LocalKargoChart, relative to a suite dir
// (hack/test/e2e/suites/<suite>), the working directory of its tests.
const (
	suiteValuesFile = "../../values.test.yaml"
	suiteLocalChart = "../../../../../charts/kargo"
)

// ReleasedKargoChart is the published chart of a Kargo release, e.g. "v1.12.8",
// using the released image, forwarding the API to localPort.
func ReleasedKargoChart(version string, localPort int) KargoChart {
	return KargoChart{
		Chart:       "oci://ghcr.io/akuity/kargo-charts/kargo",
		Version:     strings.TrimPrefix(version, "v"),
		ValuesFiles: []string{suiteValuesFile},
		// values.test.yaml points at the locally built image; use the released
		// one.
		Set: []string{
			"image.repository=ghcr.io/akuity/kargo",
			"image.tag=" + version,
		},
		Timeout:   "20m",
		LocalPort: localPort,
		// Client-side apply for the whole release: with server-side apply an
		// upgrade leaves a stub of the removed PromotionRequest webhook behind
		// (cert-manager co-owns its caBundle) and fails validation.
		ServerSide: "false",
	}
}

// LocalKargoChart is the chart from this checkout, using the locally built
// image (make hack-build), forwarding the API to localPort.
func LocalKargoChart(localPort int) KargoChart {
	return KargoChart{
		Chart:       suiteLocalChart,
		Image:       "kargo:dev",
		ValuesFiles: []string{suiteValuesFile},
		// Waits for the database, migrations and the new pods, some of which
		// may only become ready once Freight is migrated.
		Timeout:   "20m",
		LocalPort: localPort,
		// See ReleasedKargoChart.
		ServerSide: "false",
	}
}

// DumpFunc adds test-specific data, e.g. Freight from the Kargo API, to the
// dump dir of DumpKargoOnFailure.
type DumpFunc func(ctx context.Context, cfg *envconf.Config, dir string) error

// DumpKargoOnFailure dumps all Kargo projects of the chart's installation (see
// dumpKargoInstallation), followed by extra, into the temp dir if the test
// failed, so that its state can be inspected after the cluster is gone (see
// envfuncs.KeepTempDirOnFailure). Use it as a teardown step. Errors are logged
// rather than failing the test, so that the following teardown steps still
// run.
func DumpKargoOnFailure(chart KargoChart, extra ...DumpFunc) features.Func {
	return func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
		dump := func(dir string) (bool, error) {
			_, namespace := chart.HelmRelease()
			return dumpKargoInstallation(ctx, cfg, namespace, dir)
		}
		dumpKargoOnFailure(ctx, t, cfg, t.Failed(), dump, extra)
		return ctx
	}
}

func dumpKargoOnFailure(
	ctx context.Context,
	t *testing.T,
	cfg *envconf.Config,
	failed bool,
	dump func(dir string) (bool, error),
	extra []DumpFunc,
) {
	if !failed {
		return
	}
	tempDir, ok := ctx.Value(envfuncs.TmpDirKey).(string)
	if !ok {
		t.Log("no temp dir; skipping Kargo dump")
		return
	}
	dir := filepath.Join(tempDir, "dumps", strings.ReplaceAll(t.Name(), "/", "__"))
	installed, err := dump(dir)
	if err != nil {
		t.Logf("error dumping Kargo: %v", err)
	}
	if !installed {
		t.Log("Kargo is not installed; skipping Kargo dump")
		return
	}
	for _, fn := range extra {
		if err = fn(ctx, cfg, dir); err != nil {
			t.Logf("error dumping Kargo: %v", err)
		}
	}
	fmt.Printf("Kargo dump of %s written to %s\n", t.Name(), dir)
}

// SetupKargoConfig loads the Kargo CLI config into the context. Unlike the
// envfuncs.LoadKargoConfig env function, it ignores
// `kargo_cli.skip_load_config`, so tests installing Kargo themselves can load
// the config once Kargo is available.
func SetupKargoConfig(ctx context.Context, t *testing.T, _ *envconf.Config) context.Context {
	ctx, err := envfuncs.ReadKargoConfig(ctx)
	if err != nil {
		t.Fatalf("error loading kargo config: %v", err)
	}
	return ctx
}

// WaitForKargoPodsRemoved waits until no pods running an image tagged with
// version are left in the namespace and fails the test if that takes longer
// than timeout. helm --wait does not wait for pods being terminated, so use it
// after an upgrade to make sure only the new version is reachable. Completed
// pods (e.g. of CronJobs) are ignored.
func WaitForKargoPodsRemoved(namespace, version string, timeout time.Duration) features.Func {
	return func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
		var remaining []string
		err := wait.PollUntilContextTimeout(
			ctx,
			2*time.Second,
			timeout,
			true,
			func(ctx context.Context) (bool, error) {
				pods := &corev1.PodList{}
				if err := cfg.Client().Resources(namespace).List(ctx, pods); err != nil {
					return false, fmt.Errorf("error listing pods in namespace %q: %w", namespace, err)
				}
				remaining = podsWithImageTag(pods.Items, version)
				return len(remaining) == 0, nil
			},
		)
		if err != nil {
			t.Fatalf(
				"pods of version %q in namespace %q not removed after %s %v: %v",
				version, namespace, timeout, remaining, err,
			)
		}
		return ctx
	}
}

// podsWithImageTag returns the names of pods, other than completed ones, with
// a container running an image tagged with tag.
func podsWithImageTag(pods []corev1.Pod, tag string) []string {
	var names []string
	for _, pod := range pods {
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		containers := slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers)
		for _, container := range containers {
			if strings.HasSuffix(container.Image, ":"+tag) {
				names = append(names, pod.Name)
				break
			}
		}
	}
	return names
}

// RequireNoKargoPodsOf fails the test if pods running an image tagged with
// version, or any pods being terminated, are left in the namespace, e.g. to
// assert that no pod of the version upgraded from can still write.
func RequireNoKargoPodsOf(namespace, version string) features.Func {
	return func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
		pods := &corev1.PodList{}
		if err := cfg.Client().Resources(namespace).List(ctx, pods); err != nil {
			t.Fatalf("error listing pods in namespace %q: %v", namespace, err)
		}
		if old := podsWithImageTag(pods.Items, version); len(old) > 0 {
			t.Fatalf("pods of version %q left in namespace %q: %v", version, namespace, old)
		}
		if terminating := terminatingPods(pods.Items); len(terminating) > 0 {
			t.Fatalf("pods being terminated in namespace %q: %v", namespace, terminating)
		}
		return ctx
	}
}

// terminatingPods returns the names of pods being deleted.
func terminatingPods(pods []corev1.Pod) []string {
	var names []string
	for _, pod := range pods {
		if pod.DeletionTimestamp != nil {
			names = append(names, pod.Name)
		}
	}
	return names
}

// WaitForKargoRollout waits until all Deployments in the namespace are rolled
// out, as helm --wait does, and fails the test if that takes longer than
// timeout. Use it after installing with KargoChart.NoWait.
func WaitForKargoRollout(namespace string, timeout time.Duration) features.Func {
	return func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
		var pending []string
		err := wait.PollUntilContextTimeout(
			ctx,
			2*time.Second,
			timeout,
			true,
			func(ctx context.Context) (bool, error) {
				deployments := &appsv1.DeploymentList{}
				if err := cfg.Client().Resources(namespace).List(ctx, deployments); err != nil {
					return false, fmt.Errorf("error listing deployments in namespace %q: %w", namespace, err)
				}
				pending = deploymentsNotRolledOut(deployments.Items)
				return len(pending) == 0, nil
			},
		)
		if err != nil {
			t.Fatalf(
				"deployments in namespace %q not rolled out after %s %v: %v",
				namespace, timeout, pending, err,
			)
		}
		return ctx
	}
}

// deploymentsNotRolledOut returns the names of Deployments whose latest spec
// is not observed yet or whose replicas are not all updated and available.
func deploymentsNotRolledOut(deployments []appsv1.Deployment) []string {
	var names []string
	for _, deployment := range deployments {
		desired := int32(1)
		if deployment.Spec.Replicas != nil {
			desired = *deployment.Spec.Replicas
		}
		status := deployment.Status
		if status.ObservedGeneration < deployment.Generation ||
			status.UpdatedReplicas < desired ||
			status.AvailableReplicas < desired ||
			status.Replicas > status.UpdatedReplicas {
			names = append(names, deployment.Name)
		}
	}
	return names
}
