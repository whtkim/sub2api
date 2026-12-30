package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestKiroConfigDefaults(t *testing.T) {
	for _, tt := range []struct {
		name, price, mapping string
		fail                 bool
	}{
		{"empty", "", "", false},
		{"valid", "0.025", `{"special":"claude-sonnet-4.5"}`, false},
		{"free", "0", "", false},
		{"negative", "-1", "", true},
		{"nan", "NaN", "", true},
		{"bad mapping", "", `{"a":false}`, true},
		{"empty target", "", `{"a":" "}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Setenv("CONFIG_FILE", "")
			t.Setenv("DATA_DIR", t.TempDir())
			t.Setenv("KIRO_BOOTSTRAP_GROUP", "kiro")
			t.Setenv("KIRO_BOOTSTRAP_MODELS", "claude-*,auto")
			t.Setenv("KIRO_DEFAULT_CREDIT_PRICE", tt.price)
			t.Setenv("KIRO_DEFAULT_MODEL_MAPPING", tt.mapping)
			cfg, err := LoadForBootstrap()
			if tt.fail {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "kiro", cfg.Kiro.BootstrapGroup)
			require.Equal(t, []string{"claude-*", "auto"}, cfg.Kiro.BootstrapModels)
			if tt.price == "" {
				require.Nil(t, cfg.Kiro.DefaultCreditPrice)
			} else {
				require.NotNil(t, cfg.Kiro.DefaultCreditPrice)
				if tt.price == "0" {
					require.Zero(t, *cfg.Kiro.DefaultCreditPrice)
				} else {
					require.Equal(t, 0.025, *cfg.Kiro.DefaultCreditPrice)
					require.Equal(t, "claude-sonnet-4.5", cfg.Kiro.DefaultModelMapping["special"])
				}
			}
		})
	}
}

func TestKiroConfigYAML(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	file := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("CONFIG_FILE", file)
	t.Setenv("KIRO_DEFAULT_MODEL_MAPPING", "")
	t.Setenv("KIRO_DEFAULT_CREDIT_PRICE", "")
	require.NoError(t, os.WriteFile(file, []byte("kiro:\n  default_credit_price: 0.02\n  default_model_mapping:\n    short: upstream\n"), 0600))
	cfg, err := LoadForBootstrap()
	require.NoError(t, err)
	require.NotNil(t, cfg.Kiro.DefaultCreditPrice)
	require.Equal(t, 0.02, *cfg.Kiro.DefaultCreditPrice)
	require.Equal(t, "upstream", cfg.Kiro.DefaultModelMapping["short"])
}
