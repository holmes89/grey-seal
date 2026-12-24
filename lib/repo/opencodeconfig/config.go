// Package opencodeconfig renders the OpenCode config for an agent run in
// the sandbox (GREY-57, capable-model-tier-discovery D2).
//
// The run calls OpenCode Go models directly: provider "opencode-go", model
// "opencode-go/<model-id>" from the request. The rendered config refers to
// the Go key only as {env:OPENCODE_GO_API_KEY}; the key itself is a run
// secret, passed in the agent's environment and never written to a file or
// a mount. The config is passed the same way, in OPENCODE_CONFIG_CONTENT.
// LiteLLM is not involved (it stays local-only).
package opencodeconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	// GoProvider is OpenCode's provider ID for OpenCode Go.
	GoProvider = "opencode-go"
	// GoKeyEnv is the environment variable that carries the Go key.
	GoKeyEnv = "OPENCODE_GO_API_KEY"
	// ConfigContentEnv is OpenCode's inline-config environment variable.
	ConfigContentEnv = "OPENCODE_CONFIG_CONTENT"
)

var modelRe = regexp.MustCompile(`^opencode-go/[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// ValidateModel checks that model is an OpenCode Go model, such as
// "opencode-go/qwen3.8-max".
func ValidateModel(model string) error {
	if model == "" {
		return errors.New("opencodeconfig: model is required (e.g. opencode-go/qwen3.8-max)")
	}
	if !modelRe.MatchString(model) {
		return fmt.Errorf("opencodeconfig: model %q is not an %s model (%s/<model-id>)", model, GoProvider, GoProvider)
	}
	return nil
}

// config is the rendered document. Field order is the output order.
type config struct {
	Schema           string              `json:"$schema"`
	Model            string              `json:"model"`
	EnabledProviders []string            `json:"enabled_providers"`
	Provider         map[string]provider `json:"provider"`
	Permission       permission          `json:"permission"`
	Autoupdate       bool                `json:"autoupdate"`
	Share            string              `json:"share"`
}

type provider struct {
	Options providerOptions `json:"options"`
}

type providerOptions struct {
	APIKey string `json:"apiKey"`
}

// permission makes OpenCode ask before every edit and shell command, so
// each one reaches the runner's policy as session/request_permission, and
// denies web fetches.
type permission struct {
	Edit     string `json:"edit"`
	Bash     string `json:"bash"`
	Webfetch string `json:"webfetch"`
}

// Render returns the OpenCode config for a run on model.
func Render(model string) ([]byte, error) {
	if err := ValidateModel(model); err != nil {
		return nil, err
	}
	c := config{
		Schema:           "https://opencode.ai/config.json",
		Model:            model,
		EnabledProviders: []string{GoProvider},
		Provider: map[string]provider{
			GoProvider: {Options: providerOptions{APIKey: "{env:" + GoKeyEnv + "}"}},
		},
		Permission: permission{Edit: "ask", Bash: "ask", Webfetch: "deny"},
		Autoupdate: false,
		Share:      "disabled",
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(c); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// RunEnv returns the environment entries for an OpenCode run on model: the
// rendered config and the Go key. The launcher passes them to the agent's
// process (container env); neither is written to disk. It fails closed when
// the key is missing or would appear in the config.
func RunEnv(model, goKey string) ([]string, error) {
	cfg, err := Render(model)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(goKey) == "" {
		return nil, fmt.Errorf("opencodeconfig: %s runs need the Go key (%s is not configured)", GoProvider, GoKeyEnv)
	}
	if bytes.Contains(cfg, []byte(goKey)) {
		return nil, errors.New("opencodeconfig: the rendered config contains the Go key")
	}
	return []string{
		ConfigContentEnv + "=" + string(bytes.TrimSpace(cfg)),
		GoKeyEnv + "=" + goKey,
	}, nil
}
