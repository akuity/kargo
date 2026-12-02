package builtin

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	helmWrapperOnce sync.Once
	helmWrapperDir  string
	helmWrapperBin  string
	helmWrapperErr  error
)

// TestMain removes the directory testHelmWrapper built the wrapper in, if any,
// once all tests have run.
func TestMain(m *testing.M) {
	code := m.Run()
	if helmWrapperDir != "" {
		_ = os.RemoveAll(helmWrapperDir)
	}
	os.Exit(code)
}

// testHelmWrapper builds cmd/helm-wrapper once per test binary, pointing it at
// the helm found on PATH, and returns the path to the resulting executable.
func testHelmWrapper(t *testing.T) string {
	t.Helper()
	helmWrapperOnce.Do(func() {
		var helm string
		if helm, helmWrapperErr = exec.LookPath("helm"); helmWrapperErr != nil {
			helmWrapperErr = fmt.Errorf("helm is required on PATH: %w", helmWrapperErr)
			return
		}
		// Deliberately not t.TempDir(), which would be removed when the first
		// caller's test ends.
		var dir string
		if dir, helmWrapperErr = os.MkdirTemp("", "helm-wrapper-"); helmWrapperErr != nil {
			return
		}
		helmWrapperDir = dir
		bin := filepath.Join(dir, "helm-wrapper")
		cmd := exec.Command(
			"go", "build",
			// The test build doesn't need VCS info, and CI containers may
			// not trust the checkout, which would make VCS stamping fail.
			"-buildvcs=false",
			"-ldflags", "-X main.helmPath="+helm,
			"-o", bin,
			"github.com/akuity/kargo/cmd/helm-wrapper",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			helmWrapperErr = fmt.Errorf("error building helm-wrapper: %w: %s", err, out)
			return
		}
		helmWrapperBin = bin
	})
	require.NoError(t, helmWrapperErr)
	return helmWrapperBin
}
