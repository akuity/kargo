package envfuncs

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/yaml"

	"github.com/akuity/kargo/hack/test/e2e/envs"
)

type ContextKey string

const EnvKey ContextKey = "env"
const TmpDirKey ContextKey = "tmpdir"
const TestFailuresKey ContextKey = "test_failures"
const KeepTempDirKey ContextKey = "keep_temp_dir"

// KeepTempDirMode tells TeardownTempDir when to keep the temp dir.
type KeepTempDirMode string

const (
	KeepTempDirAlways    KeepTempDirMode = "always"
	KeepTempDirOnFailure KeepTempDirMode = "on_failure"
)

var envFileName string

func init() {
	flag.StringVar(&envFileName, "env-file", "home_config.yaml", "E2E test environment file")
}

func LoadEnvFile(ctx context.Context, _ *envconf.Config) (context.Context, error) {
	envMap := map[string]any{}
	configBytes, err := envs.Envs.ReadFile(envFileName)
	fmt.Printf("Env file: %s\n", envFileName)
	if err != nil {
		return ctx, err
	}
	if err := yaml.Unmarshal(configBytes, &envMap); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, EnvKey, envMap), nil
}

func GetEnv(ctx context.Context, path []string) (any, error) {
	env := ctx.Value(EnvKey)
	val := env
	for _, key := range path {
		if current, ok := val.(map[string]any); ok {
			if val, ok = current[key]; ok {
				continue
			}
			return nil, fmt.Errorf("path %v is not found in env map %v", path, env)
		}
		return nil, fmt.Errorf("env %v is not a map: %v", key, val)
	}
	return val, nil
}

func GetEnvMap(ctx context.Context, path []string) (map[string]any, error) {
	env, err := GetEnv(ctx, path)
	if err == nil {
		if envMap, ok := env.(map[string]any); ok {
			return envMap, nil
		}
		return nil, fmt.Errorf("cannot convert env to map %v", env)
	}
	return nil, err
}

func GetValueOrEnv(ctx context.Context, valueKey ContextKey, path []string) (any, error) {
	if value := ctx.Value(valueKey); value != nil {
		return value, nil
	}
	return GetEnv(ctx, path)
}

func SetupTempDir(ctx context.Context, _ *envconf.Config) (context.Context, error) {
	tempDir, err := os.MkdirTemp("", "kargo-e2e-")
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, TmpDirKey, tempDir), nil
}

// TeardownTempDir removes the temp dir, unless KeepTempDirKey asks to keep it
// (see SetupKeepTempDir).
func TeardownTempDir(ctx context.Context, _ *envconf.Config) (context.Context, error) {
	tempDir, ok := ctx.Value(TmpDirKey).(string)
	if !ok {
		return ctx, nil
	}
	mode, _ := ctx.Value(KeepTempDirKey).(KeepTempDirMode)
	switch mode {
	case KeepTempDirAlways:
		fmt.Printf("Keeping temp dir %s\n", tempDir)
		return ctx, nil
	case KeepTempDirOnFailure:
		if failures, ok := ctx.Value(TestFailuresKey).(*TestFailures); ok {
			if failed := failures.Tests(); len(failed) > 0 {
				names := make([]string, len(failed))
				for i, t := range failed {
					names[i] = t.Name()
				}
				fmt.Printf("Keeping temp dir %s of failed tests %s\n", tempDir, strings.Join(names, ", "))
				return ctx, nil
			}
		}
	}
	if err := os.RemoveAll(tempDir); err != nil {
		return ctx, err
	}
	return ctx, nil
}

// SetupKeepTempDir returns an env setup function telling TeardownTempDir when
// to keep the temp dir.
func SetupKeepTempDir(mode KeepTempDirMode) func(context.Context, *envconf.Config) (context.Context, error) {
	return func(ctx context.Context, _ *envconf.Config) (context.Context, error) {
		return context.WithValue(ctx, KeepTempDirKey, mode), nil
	}
}

// TestFailures records failed tests by name. It is stored in the env context
// as a pointer (see SetupTestFailures), so that test hooks can record into it
// and env Finish functions read it. It is guarded by a mutex, as tests may run
// in parallel.
//
// The recorded tests have completed by the time env Finish functions run:
// only Name, Failed and Skipped may be called on them then. Logging, failing
// and Attr panic after completion, and ArtifactDir is removed on completion
// unless go test runs with -artifacts.
type TestFailures struct {
	mu     sync.Mutex
	failed map[string]*testing.T
}

// Record records t as failed.
func (f *TestFailures) Record(t *testing.T) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed[t.Name()] = t
}

// Tests returns the failed tests sorted by name.
func (f *TestFailures) Tests() []*testing.T {
	f.mu.Lock()
	defer f.mu.Unlock()
	tests := make([]*testing.T, 0, len(f.failed))
	for _, t := range f.failed {
		tests = append(tests, t)
	}
	slices.SortFunc(tests, func(a, b *testing.T) int {
		return strings.Compare(a.Name(), b.Name())
	})
	return tests
}

// SetupTestFailures stores an empty TestFailures in the context.
func SetupTestFailures(ctx context.Context, _ *envconf.Config) (context.Context, error) {
	return context.WithValue(ctx, TestFailuresKey, &TestFailures{failed: map[string]*testing.T{}}), nil
}

// RecordTestFailure is an AfterEachTest hook recording t in the TestFailures
// from the context if it failed. It is a no-op without TestFailures.
func RecordTestFailure(ctx context.Context, _ *envconf.Config, t *testing.T) (context.Context, error) {
	if !t.Failed() {
		return ctx, nil
	}
	fmt.Printf("Test %s failed\n", t.Name())
	if failures, ok := ctx.Value(TestFailuresKey).(*TestFailures); ok {
		failures.Record(t)
	}
	return ctx, nil
}
