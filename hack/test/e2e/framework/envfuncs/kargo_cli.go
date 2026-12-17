package envfuncs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/pkg/utils"
	"sigs.k8s.io/yaml"

	env "github.com/akuity/kargo/hack/test/e2e/envs"
	"github.com/akuity/kargo/pkg/cli/config"
)

const KargoConfigKey ContextKey = "kargo_config"

const ConfigHomeVar string = "XDG_CONFIG_HOME"

func KargoLogin(ctx context.Context, _ *envconf.Config) (context.Context, error) {
	loginConfigVal, err := GetEnv(ctx, []string{"kargo_cli", "kargo_login"})
	if err != nil {
		fmt.Printf("Kargo login disabled, skipping \n")
		return ctx, nil
	}

	kargoHost, err := GetValueOrEnv(ctx, KargoHostKey, []string{"kargo_cli", "kargo_login", "kargo_host"})
	if err != nil {
		fmt.Printf("%v is not set, skipping kargo login \n", KargoHostKey)
		return ctx, nil
	}

	kargoPassword, err := GetValueOrEnv(ctx, KargoPasswordKey, []string{"kargo_cli", "kargo_login", "kargo_password"})
	if err != nil {
		fmt.Printf("%v is not set, skipping kargo login \n", KargoPasswordKey)
		return ctx, nil
	}

	ctx, finalize, err := processLoginConfig(ctx, loginConfigVal)
	if finalize != nil {
		defer finalize()
	}
	if err != nil {
		return ctx, err
	}

	fmt.Printf("Kargo login \n")

	cmd := fmt.Sprintf("kargo login %s --admin --password %s", kargoHost, kargoPassword)
	p := utils.RunCommandContext(ctx, cmd)
	if p.Err() != nil {
		outBytes, outErr := io.ReadAll(p.Out())
		if outErr != nil {
			return ctx, fmt.Errorf("kargo login failed: %w %w", p.Err(), outErr)
		}
		return ctx, fmt.Errorf("kargo login failed: %w : %s", p.Err(), outBytes)
	}

	return ctx, nil
}

func processLoginConfig(ctx context.Context, loginConfigVal any) (context.Context, func(), error) {
	if loginConfig, ok := loginConfigVal.(map[string]any); ok {
		// There are extra fields in the config
		// Using tmpdir for config home
		rawUseTmpConfigHome, present := loginConfig["use_tmp_config_home"]
		useTmpConfigHome, isBool := rawUseTmpConfigHome.(bool)
		if present && !isBool {
			return ctx, nil, fmt.Errorf(
				"kargo_cli.kargo_login.use_tmp_config_home must be a boolean, got %T",
				rawUseTmpConfigHome,
			)
		}
		if useTmpConfigHome {
			oldConfigHome := os.Getenv(ConfigHomeVar)

			tempdir, _ := ctx.Value(TmpDirKey).(string)
			if tempdir == "" {
				return ctx, nil, fmt.Errorf("temp dir is not set up; cannot create tmp config home")
			}

			tmpConfigHome := filepath.Join(tempdir, "config")

			configFile := filepath.Join(tmpConfigHome, "kargo", "config")
			ctx = context.WithValue(ctx, KargoConfigKey, configFile)

			os.Setenv(ConfigHomeVar, tmpConfigHome)
			return ctx, func() {
				if oldConfigHome == "" {
					os.Unsetenv(ConfigHomeVar)
				} else {
					os.Setenv(ConfigHomeVar, oldConfigHome)
				}
			}, nil
		}
	}
	return ctx, nil, nil
}

// LoadKargoConfig loads the Kargo CLI config into the context at env setup.
// It no-ops when the env file sets `kargo_cli.skip_load_config: true`, e.g.
// when Kargo is installed by the test itself, which then loads the config with
// ReadKargoConfig once Kargo is available.
func LoadKargoConfig(ctx context.Context, _ *envconf.Config) (context.Context, error) {
	skip, err := skipLoadKargoConfig(ctx)
	if err != nil {
		return ctx, err
	}
	if skip {
		fmt.Println("kargo_cli.skip_load_config is set; skipping kargo config loading")
		return ctx, nil
	}
	return ReadKargoConfig(ctx)
}

func skipLoadKargoConfig(ctx context.Context) (bool, error) {
	rawSkip, err := GetEnv(ctx, []string{"kargo_cli", "skip_load_config"})
	if err != nil {
		// Not set
		return false, nil
	}
	skip, ok := rawSkip.(bool)
	if !ok {
		return false, fmt.Errorf("kargo_cli.skip_load_config must be a boolean, got %T", rawSkip)
	}
	return skip, nil
}

// ReadKargoConfig loads the Kargo CLI config into the context. A config file
// set in the context (e.g. by KargoLogin) takes precedence over `config_file`
// and `kargo_config` from the `kargo_cli` env section.
func ReadKargoConfig(ctx context.Context) (context.Context, error) {
	if kargoConfig := ctx.Value(KargoConfigKey); kargoConfig != nil {
		// Config already set
		if fileName, ok := kargoConfig.(string); ok {
			// Config is set as a file
			kargoConfig, err := loadConfigFromFile(fileName)
			if err != nil {
				return ctx, err
			}
			return withKargoConfig(ctx, kargoConfig), nil
		}
		// Config is already parsed
		return ctx, nil
	}
	if kargoEnv, err := GetEnvMap(ctx, []string{"kargo_cli"}); err == nil {
		if kargoConfigFile, ok := kargoEnv["config_file"].(string); ok {
			kargoConfig, err := loadConfigFromFile(kargoConfigFile)
			if err != nil {
				return ctx, err
			}
			return withKargoConfig(ctx, kargoConfig), nil
		}
		if kargoConfigEnv, ok := kargoEnv["kargo_config"].(map[string]any); ok {
			kargoConfig, err := loadConfigFromEnv(kargoConfigEnv)
			if err != nil {
				return ctx, err
			}
			return withKargoConfig(ctx, kargoConfig), nil
		}
	}

	return ctx, fmt.Errorf("cannot load kargo_config from env")
}

func withKargoConfig(ctx context.Context, kargoConfig config.CLIConfig) context.Context {
	return context.WithValue(ctx, KargoConfigKey, kargoConfig)
}

func loadConfigFromEnv(kargoEnv map[string]any) (cfg config.CLIConfig, err error) {
	kargoConfig := config.CLIConfig{}
	jsonData, err := json.Marshal(kargoEnv)
	if err != nil {
		return config.CLIConfig{}, err
	}
	err = json.Unmarshal(jsonData, &kargoConfig)
	return kargoConfig, err
}

func loadConfigFromFile(fileName string) (cfg config.CLIConfig, err error) {
	if strings.HasPrefix(fileName, "~") {
		fileName = strings.Replace(fileName, "~", os.Getenv("HOME"), 1)
	}
	var configBytes []byte
	if strings.HasPrefix(fileName, "/") {
		fmt.Printf("Reading kargo config from file %v\n", fileName)
		// #nosec G703 -- The path comes from the e2e env file, chosen by the
		// developer running the tests.
		configBytes, err = os.ReadFile(fileName)
	} else {
		fmt.Printf("Reading kargo config from embedded env %v\n", fileName)
		configBytes, err = env.Envs.ReadFile(filepath.Join("envs", fileName))
	}

	if err != nil {
		return config.CLIConfig{}, err
	}
	if err := yaml.Unmarshal(configBytes, &cfg); err != nil {
		return config.CLIConfig{}, err
	}
	return cfg, nil
}
