package utils

import (
	"log"
	"os"
	"slices"
	"testing"

	"sigs.k8s.io/e2e-framework/pkg/env"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/pkg/types"

	"github.com/akuity/kargo/hack/test/e2e/framework/envfuncs"
	"github.com/akuity/kargo/hack/test/e2e/framework/funcsloader"
)

var (
	TestEnv env.Environment
)

// InitEnv sets up TestEnv with the default setup and teardown functions and
// runs the tests.
func InitEnv(m *testing.M) {
	NewEnvBuilder().Run(m)
}

// EnvBuilder sets up TestEnv with the default setup and teardown functions
// (see funcsloader.GetFuncs) and optional extras.
type EnvBuilder struct {
	afterEachTest []types.TestEnvFunc
	keepTempDir   envfuncs.KeepTempDirMode
}

func NewEnvBuilder() *EnvBuilder {
	return &EnvBuilder{}
}

// WithAfterEachTest registers functions run after each TestEnv.Test. Env setup
// then adds an empty envfuncs.TestFailures to the context, in which they can
// record failed tests (see envfuncs.RecordTestFailure).
func (b *EnvBuilder) WithAfterEachTest(fns ...types.TestEnvFunc) *EnvBuilder {
	b.afterEachTest = append(b.afterEachTest, fns...)
	return b
}

// KeepTempDir makes env teardown keep the temp dir always or when a test
// recorded as failed in envfuncs.TestFailures.
func (b *EnvBuilder) KeepTempDir(mode envfuncs.KeepTempDirMode) *EnvBuilder {
	b.keepTempDir = mode
	return b
}

// Run sets up TestEnv and runs the tests.
func (b *EnvBuilder) Run(m *testing.M) {
	setup, finish := b.envFuncs()

	cfg, err := envconf.NewFromFlags()
	if err != nil {
		log.Fatalf("envconf failed: %s", err)
	}

	TestEnv = env.NewWithConfig(cfg)

	// Run setup functions loaded from test env
	TestEnv.Setup(setup...)

	// Run teardown functions loaded from test env
	TestEnv.Finish(finish...)

	if len(b.afterEachTest) > 0 {
		TestEnv.AfterEachTest(b.afterEachTest...)
	}

	// Use Environment.Run to launch the test
	os.Exit(TestEnv.Run(m))
}

// envFuncs returns the setup and teardown functions. The extra setup functions
// go first, so that their context values are set even if cluster setup fails.
func (b *EnvBuilder) envFuncs() ([]env.Func, []env.Func) {
	setup, finish := funcsloader.GetFuncs()
	var extra []env.Func
	if len(b.afterEachTest) > 0 {
		extra = append(extra, envfuncs.SetupTestFailures)
	}
	if b.keepTempDir != "" {
		extra = append(extra, envfuncs.SetupKeepTempDir(b.keepTempDir))
	}
	return slices.Concat(extra, setup), finish
}
