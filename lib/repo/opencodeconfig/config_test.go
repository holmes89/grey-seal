package opencodeconfig_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/holmes89/grey-seal/lib/repo/opencodeconfig"
)

// A made-up key shaped like a real one; it must never reach the config.
const testKey = "sk-ocgo-test-0123456789abcdefghijklmnopqrstuvwxyz"

type ConfigSuite struct{ suite.Suite }

func TestConfigSuite(t *testing.T) { suite.Run(t, new(ConfigSuite)) }

func (s *ConfigSuite) TestRenderMatchesGolden() {
	got, err := opencodeconfig.Render("opencode-go/qwen3.8-max")
	s.Require().NoError(err)
	want, err := os.ReadFile(filepath.Join("testdata", "qwen3.8-max.json"))
	s.Require().NoError(err)
	s.Equal(string(want), string(got))
}

func (s *ConfigSuite) TestRenderUsesTheRequestedModel() {
	got, err := opencodeconfig.Render("opencode-go/glm-5.3")
	s.Require().NoError(err)
	var doc map[string]any
	s.Require().NoError(json.Unmarshal(got, &doc))
	s.Equal("opencode-go/glm-5.3", doc["model"])
	s.Equal([]any{"opencode-go"}, doc["enabled_providers"])
}

func (s *ConfigSuite) TestModelValidation() {
	for _, ok := range []string{"opencode-go/qwen3.8-max", "opencode-go/kimi-k3.1-pro", "opencode-go/a:b_c"} {
		s.NoError(opencodeconfig.ValidateModel(ok), ok)
	}
	for _, bad := range []string{"", "qwen3.8-max", "litellm/qwen-coder", "ollama/qwen3:8b", "opencode-go/", "opencode-go/x y", `opencode-go/x"}`, "opencode-go/../x"} {
		s.Error(opencodeconfig.ValidateModel(bad), bad)
		_, err := opencodeconfig.Render(bad)
		s.Error(err, bad)
	}
}

// The key travels only as its own env entry; the config, the only thing a
// launcher might ever write, refers to it by name.
func (s *ConfigSuite) TestRunEnvKeepsTheKeyOutOfTheConfig() {
	env, err := opencodeconfig.RunEnv("opencode-go/qwen3.8-max", testKey)
	s.Require().NoError(err)
	s.Require().Len(env, 2)

	cfg, ok := strings.CutPrefix(env[0], opencodeconfig.ConfigContentEnv+"=")
	s.Require().True(ok)
	s.NotContains(cfg, testKey)
	s.Contains(cfg, "{env:OPENCODE_GO_API_KEY}")
	s.True(json.Valid([]byte(cfg)))
	s.Equal(opencodeconfig.GoKeyEnv+"="+testKey, env[1])

	rendered, err := opencodeconfig.Render("opencode-go/qwen3.8-max")
	s.Require().NoError(err)
	s.NotContains(string(rendered), testKey)
	s.Equal(strings.TrimSpace(string(rendered)), cfg)
}

func (s *ConfigSuite) TestRunEnvFailsClosed() {
	_, err := opencodeconfig.RunEnv("opencode-go/qwen3.8-max", "  ")
	s.ErrorContains(err, "OPENCODE_GO_API_KEY")
	_, err = opencodeconfig.RunEnv("litellm/qwen-coder", testKey)
	s.Error(err)
	// A "key" that shows up in the config is refused rather than passed.
	_, err = opencodeconfig.RunEnv("opencode-go/qwen3.8-max", "opencode-go")
	s.ErrorContains(err, "contains the Go key")
}
