package utils

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/e2e-framework/pkg/envconf"

	"github.com/akuity/kargo/hack/test/e2e/framework/envfuncs"
)

func TestPodsWithImageTag(t *testing.T) {
	pod := func(name, image string, phase corev1.PodPhase) corev1.Pod {
		return corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Image: image}},
			},
			Status: corev1.PodStatus{Phase: phase},
		}
	}
	testCases := []struct {
		name   string
		pods   []corev1.Pod
		assert func(*testing.T, []string)
	}{
		{
			name: "no pods",
			assert: func(t *testing.T, names []string) {
				require.Empty(t, names)
			},
		},
		{
			name: "only other versions",
			pods: []corev1.Pod{
				pod("api-new", "kargo:dev", corev1.PodRunning),
				pod("api-other", "ghcr.io/akuity/kargo:v1.12.80", corev1.PodRunning),
			},
			assert: func(t *testing.T, names []string) {
				require.Empty(t, names)
			},
		},
		{
			name: "completed pods of the version",
			pods: []corev1.Pod{
				pod("gc-ok", "ghcr.io/akuity/kargo:v1.12.8", corev1.PodSucceeded),
				pod("gc-failed", "ghcr.io/akuity/kargo:v1.12.8", corev1.PodFailed),
			},
			assert: func(t *testing.T, names []string) {
				require.Empty(t, names)
			},
		},
		{
			name: "pods of the version",
			pods: []corev1.Pod{
				pod("api-new", "kargo:dev", corev1.PodRunning),
				pod("api-old", "ghcr.io/akuity/kargo:v1.12.8", corev1.PodRunning),
				pod("controller-old", "ghcr.io/akuity/kargo:v1.12.8", corev1.PodPending),
			},
			assert: func(t *testing.T, names []string) {
				require.Equal(t, []string{"api-old", "controller-old"}, names)
			},
		},
		{
			name: "init container of the version",
			pods: []corev1.Pod{{
				ObjectMeta: metav1.ObjectMeta{Name: "api-old"},
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{{Image: "ghcr.io/akuity/kargo:v1.12.8"}},
					Containers:     []corev1.Container{{Image: "kargo:dev"}},
				},
			}},
			assert: func(t *testing.T, names []string) {
				require.Equal(t, []string{"api-old"}, names)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.assert(t, podsWithImageTag(testCase.pods, "v1.12.8"))
		})
	}
}

func TestDumpKargoOnFailure(t *testing.T) {
	const tempDir = "/tmp/kargo-e2e-test"
	type calls struct {
		dumpDir  string
		extraDir string
	}
	testCases := []struct {
		name      string
		failed    bool
		tempDir   bool
		installed bool
		dumpErr   error
		assert    func(*testing.T, calls)
	}{
		{
			name:      "not failed",
			tempDir:   true,
			installed: true,
			assert: func(t *testing.T, c calls) {
				require.Empty(t, c.dumpDir)
				require.Empty(t, c.extraDir)
			},
		},
		{
			name:      "no temp dir",
			failed:    true,
			installed: true,
			assert: func(t *testing.T, c calls) {
				require.Empty(t, c.dumpDir)
				require.Empty(t, c.extraDir)
			},
		},
		{
			name:    "Kargo not installed",
			failed:  true,
			tempDir: true,
			assert: func(t *testing.T, c calls) {
				require.NotEmpty(t, c.dumpDir)
				require.Empty(t, c.extraDir)
			},
		},
		{
			name:      "Kargo installed",
			failed:    true,
			tempDir:   true,
			installed: true,
			assert: func(t *testing.T, c calls) {
				dir := filepath.Join(tempDir, "dumps", "TestDumpKargoOnFailure__Kargo_installed")
				require.Equal(t, dir, c.dumpDir)
				require.Equal(t, dir, c.extraDir)
			},
		},
		{
			name:      "dump error",
			failed:    true,
			tempDir:   true,
			installed: true,
			dumpErr:   errors.New("partial dump"),
			assert: func(t *testing.T, c calls) {
				require.NotEmpty(t, c.dumpDir)
				require.Equal(t, c.dumpDir, c.extraDir)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx := context.Background()
			if testCase.tempDir {
				ctx = context.WithValue(ctx, envfuncs.TmpDirKey, tempDir)
			}
			var c calls
			dump := func(dir string) (bool, error) {
				c.dumpDir = dir
				return testCase.installed, testCase.dumpErr
			}
			extra := func(_ context.Context, _ *envconf.Config, dir string) error {
				c.extraDir = dir
				return nil
			}
			dumpKargoOnFailure(ctx, t, nil, testCase.failed, dump, []DumpFunc{extra})
			testCase.assert(t, c)
		})
	}
}

func TestTerminatingPods(t *testing.T) {
	now := metav1.Now()
	pods := []corev1.Pod{
		{ObjectMeta: metav1.ObjectMeta{Name: "running"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "terminating", DeletionTimestamp: &now}},
	}
	require.Empty(t, terminatingPods(pods[:1]))
	require.Equal(t, []string{"terminating"}, terminatingPods(pods))
}

func TestDeploymentsNotRolledOut(t *testing.T) {
	deployment := func(
		name string,
		replicas *int32,
		generation int64,
		status appsv1.DeploymentStatus,
	) appsv1.Deployment {
		return appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: name, Generation: generation},
			Spec:       appsv1.DeploymentSpec{Replicas: replicas},
			Status:     status,
		}
	}
	two := int32(2)
	rolledOut := appsv1.DeploymentStatus{
		ObservedGeneration: 2,
		Replicas:           2,
		UpdatedReplicas:    2,
		AvailableReplicas:  2,
	}
	testCases := []struct {
		name        string
		deployments []appsv1.Deployment
		assert      func(*testing.T, []string)
	}{
		{
			name: "rolled out",
			deployments: []appsv1.Deployment{
				deployment("api", &two, 2, rolledOut),
				// Replicas default to 1
				deployment("controller", nil, 1, appsv1.DeploymentStatus{
					ObservedGeneration: 1,
					Replicas:           1,
					UpdatedReplicas:    1,
					AvailableReplicas:  1,
				}),
			},
			assert: func(t *testing.T, names []string) {
				require.Empty(t, names)
			},
		},
		{
			name: "not rolled out",
			deployments: []appsv1.Deployment{
				deployment("not-observed", &two, 3, rolledOut),
				deployment("not-updated", &two, 2, appsv1.DeploymentStatus{
					ObservedGeneration: 2,
					Replicas:           2,
					UpdatedReplicas:    1,
					AvailableReplicas:  2,
				}),
				deployment("not-available", &two, 2, appsv1.DeploymentStatus{
					ObservedGeneration: 2,
					Replicas:           2,
					UpdatedReplicas:    2,
					AvailableReplicas:  1,
				}),
				// The new pod is available, the old one is still running
				deployment("old-replicas", &two, 2, appsv1.DeploymentStatus{
					ObservedGeneration: 2,
					Replicas:           3,
					UpdatedReplicas:    2,
					AvailableReplicas:  3,
				}),
			},
			assert: func(t *testing.T, names []string) {
				require.Equal(
					t,
					[]string{"not-observed", "not-updated", "not-available", "old-replicas"},
					names,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.assert(t, deploymentsNotRolledOut(testCase.deployments))
		})
	}
}
