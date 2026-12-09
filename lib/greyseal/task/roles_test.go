package task_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/holmes89/grey-seal/lib/greyseal/task"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeRole(t *testing.T, dir, name, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
}

func TestLoadRoles_EmbeddedDefaults(t *testing.T) {
	roles, err := task.LoadRoles("")
	require.NoError(t, err)

	expected := map[string]struct {
		timeout time.Duration
		caller  string
	}{
		// Generous: these run in background work on a CPU-only host, where a
		// 1B model's briefing took minutes in the live check.
		"andre.briefing.compose":    {10 * time.Minute, "sealion"},
		"sealion.candidate.summary": {5 * time.Minute, "sealion"},
		"loggerhead.week.narrative": {10 * time.Minute, "loggerhead"},
	}
	for slug, want := range expected {
		role, ok := roles.Get(slug)
		require.True(t, ok, slug)
		assert.Equal(t, "andre-small", role.ModelAlias, slug)
		assert.Equal(t, []string{want.caller}, role.Callers, slug)
		assert.NotEmpty(t, role.System, slug)
		assert.NotEmpty(t, role.OutputSchema, slug)
		assert.Equal(t, want.timeout, role.CallTimeout(), slug)
		assert.Equal(t, 2, role.MaxAttempts, slug)
	}
	assert.Len(t, roles.List(), 3)
}

func TestLoadRoles_OverlayReplacesAndAdds(t *testing.T) {
	dir := t.TempDir()
	writeRole(t, dir, "a.yaml", `
slug: andre.briefing.compose
model_alias: andre-big
system: replaced
`)
	writeRole(t, dir, "b.yaml", `
slug: sheep.thesis
model_alias: sheep-small
system: propose theses
max_attempts: 1
`)
	roles, err := task.LoadRoles(dir)
	require.NoError(t, err)

	role, ok := roles.Get("andre.briefing.compose")
	require.True(t, ok)
	assert.Equal(t, "andre-big", role.ModelAlias)
	assert.Equal(t, "replaced", role.System)
	assert.Equal(t, task.DefaultTimeout, role.CallTimeout())

	role, ok = roles.Get("sheep.thesis")
	require.True(t, ok)
	assert.Equal(t, 1, role.MaxAttempts)
	assert.Len(t, roles.List(), 4)
}

func TestLoadRoles_Rejects(t *testing.T) {
	cases := map[string]string{
		"unknown key":       "slug: x\nmodel_alias: m\nsystem: s\nprompt: nope\n",
		"missing slug":      "model_alias: m\nsystem: s\n",
		"missing alias":     "slug: x\nsystem: s\n",
		"missing system":    "slug: x\nmodel_alias: m\n",
		"schema not json":   "slug: x\nmodel_alias: m\nsystem: s\noutput_schema: '{nope'\n",
		"schema not schema": "slug: x\nmodel_alias: m\nsystem: s\noutput_schema: '{\"type\": 12}'\n",
		"bad timeout":       "slug: x\nmodel_alias: m\nsystem: s\ntimeout: soon\n",
		"negative attempts": "slug: x\nmodel_alias: m\nsystem: s\nmax_attempts: -1\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeRole(t, dir, "r.yaml", body)
			_, err := task.LoadRoles(dir)
			assert.Error(t, err)
		})
	}

	t.Run("duplicate slug in one dir", func(t *testing.T) {
		dir := t.TempDir()
		writeRole(t, dir, "a.yaml", "slug: x\nmodel_alias: m\nsystem: s\n")
		writeRole(t, dir, "b.yaml", "slug: x\nmodel_alias: m\nsystem: s\n")
		_, err := task.LoadRoles(dir)
		assert.ErrorContains(t, err, "duplicate")
	})

	t.Run("missing dir", func(t *testing.T) {
		_, err := task.LoadRoles(filepath.Join(t.TempDir(), "nope"))
		assert.Error(t, err)
	})
}
