package task

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed defaults/*.yaml
var defaultsFS embed.FS

var _ Roles = (*roleRegistry)(nil)

type roleRegistry struct {
	order  []string
	bySlug map[string]Role
}

// LoadRoles builds the role catalog from the embedded defaults, then layers
// every *.yaml file in dir on top (a file with a known slug replaces that
// role, a new slug adds one). An empty dir uses the defaults only; a dir
// that does not exist is an error so a mistyped TASK_ROLES_DIR is not
// silently ignored. Unknown YAML keys are rejected.
func LoadRoles(dir string) (Roles, error) {
	r := &roleRegistry{bySlug: map[string]Role{}}

	embedded, err := readRoles(defaultsFS, "defaults")
	if err != nil {
		return nil, fmt.Errorf("load embedded task roles: %w", err)
	}
	if err := r.add(embedded); err != nil {
		return nil, err
	}

	if dir != "" {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("task roles dir %s is not a readable directory", dir)
		}
		files, err := readRoles(os.DirFS(dir), ".")
		if err != nil {
			return nil, fmt.Errorf("load task roles from %s: %w", dir, err)
		}
		if err := r.add(files); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// readRoles parses every *.yaml file under root, in file-name order.
func readRoles(fsys fs.FS, root string) ([]Role, error) {
	paths, err := fs.Glob(fsys, filepath.ToSlash(filepath.Join(root, "*.yaml")))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	var out []Role
	for _, p := range paths {
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, err
		}
		var role Role
		dec := yaml.NewDecoder(strings.NewReader(string(raw)))
		dec.KnownFields(true)
		if err := dec.Decode(&role); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if err := role.normalize(); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out = append(out, role)
	}
	return out, nil
}

func (role *Role) normalize() error {
	role.Slug = strings.TrimSpace(role.Slug)
	role.ModelAlias = strings.TrimSpace(role.ModelAlias)
	role.OutputSchema = strings.TrimSpace(role.OutputSchema)
	if role.Slug == "" {
		return fmt.Errorf("slug is required")
	}
	if role.ModelAlias == "" {
		return fmt.Errorf("role %s: model_alias is required", role.Slug)
	}
	if strings.TrimSpace(role.System) == "" {
		return fmt.Errorf("role %s: system is required", role.Slug)
	}
	if role.OutputSchema != "" {
		if !json.Valid([]byte(role.OutputSchema)) {
			return fmt.Errorf("role %s: output_schema is not valid JSON", role.Slug)
		}
		if _, err := compileSchema(role.OutputSchema); err != nil {
			return fmt.Errorf("role %s: output_schema: %w", role.Slug, err)
		}
	}
	if role.MaxTokens < 0 || role.MaxAttempts < 0 {
		return fmt.Errorf("role %s: max_tokens and max_attempts must not be negative", role.Slug)
	}
	role.timeout = DefaultTimeout
	if role.Timeout != "" {
		d, err := time.ParseDuration(role.Timeout)
		if err != nil || d <= 0 {
			return fmt.Errorf("role %s: timeout %q is not a positive duration", role.Slug, role.Timeout)
		}
		role.timeout = d
	}
	if role.MaxAttempts == 0 {
		role.MaxAttempts = DefaultMaxAttempts
	}
	return nil
}

// add merges roles into the registry. Duplicate slugs within one source are
// an error; across sources the later one wins.
func (r *roleRegistry) add(roles []Role) error {
	seen := map[string]bool{}
	for _, role := range roles {
		if seen[role.Slug] {
			return fmt.Errorf("duplicate task role slug %q", role.Slug)
		}
		seen[role.Slug] = true
		if _, ok := r.bySlug[role.Slug]; !ok {
			r.order = append(r.order, role.Slug)
		}
		r.bySlug[role.Slug] = role
	}
	return nil
}

func (r *roleRegistry) Get(slug string) (Role, bool) {
	role, ok := r.bySlug[slug]
	return role, ok
}

func (r *roleRegistry) List() []Role {
	out := make([]Role, 0, len(r.order))
	for _, slug := range r.order {
		out = append(out, r.bySlug[slug])
	}
	return out
}

// CallTimeout is the per-call timeout the role resolves to.
func (role Role) CallTimeout() time.Duration {
	if role.timeout <= 0 {
		return DefaultTimeout
	}
	return role.timeout
}
