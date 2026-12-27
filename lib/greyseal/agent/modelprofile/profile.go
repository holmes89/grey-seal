// Package modelprofile is the model profile an agent role runs under: which
// model it uses, which families it may use, which retention it accepts and
// how much one run may spend (capable-model-tier-discovery). Honeybee owns
// the profiles (ModelProfile, HONE-11); grey-seal enforces them.
//
// Until grey-seal calls Honeybee's ResolveRole, Builtin serves the builder
// and inspector profiles as Honeybee seeds them
// (catalog/model_profiles/{builder,inspector}.yaml). The types carry what
// the checks need, so a Honeybee-backed Source can fill them from the
// ModelProfile proto without grey-seal importing Honeybee.
package modelprofile

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Retention is what a provider keeps of a prompt, strictest first.
type Retention int

const (
	RetentionUnspecified Retention = iota
	// RetentionZeroDay keeps nothing.
	RetentionZeroDay
	// RetentionAgreement is zero retention under an agreement that ends on
	// Model.RetentionUntil; after it the model counts as standard.
	RetentionAgreement
	// RetentionStandard keeps prompts under the provider's terms, without
	// training on them.
	RetentionStandard
	// RetentionContributor trains on prompts. Never allowed.
	RetentionContributor
)

func (r Retention) String() string {
	switch r {
	case RetentionZeroDay:
		return "zero_day"
	case RetentionAgreement:
		return "agreement"
	case RetentionStandard:
		return "standard"
	case RetentionContributor:
		return "contributor"
	}
	return "unspecified"
}

// Tier is where a profile's models run.
type Tier string

const (
	TierOrchestrator Tier = "orchestrator"
	TierCapable      Tier = "capable"
	TierLocal        Tier = "local"
)

// Model is one model a profile may use.
type Model struct {
	// ID is the harness model id, e.g. "opencode-go/qwen3.8-max".
	ID string
	// Family groups models for independence, e.g. "qwen".
	Family    string
	Retention Retention
	// RetentionUntil is the last day (YYYY-MM-DD) of an agreement.
	RetentionUntil string
}

// EffectiveRetention is m's retention on day: an agreement past its last
// day, or with no valid last day, counts as standard.
func (m Model) EffectiveRetention(day time.Time) Retention {
	if m.Retention != RetentionAgreement {
		return m.Retention
	}
	until, err := time.Parse(time.DateOnly, m.RetentionUntil)
	if err != nil || day.UTC().Format(time.DateOnly) > until.Format(time.DateOnly) {
		return RetentionStandard
	}
	return RetentionAgreement
}

// Profile is one role's model profile.
type Profile struct {
	// Slug names the profile; it is the role's slug.
	Slug string
	Tier Tier
	// Preferred is the model a run uses unless it asks for Alternate.
	Preferred Model
	// Alternate, when set, may be used instead (preferred unavailable or
	// over its limit).
	Alternate *Model
	// AllowedFamilies, when set, are the only families the profile may use.
	AllowedFamilies []string
	// IndependentOf names roles whose runs on the same ticket must use a
	// different family (an inspector names its builder).
	IndependentOf []string
	// PrivateRepoRetention and PublicRepoRetention are the least strict
	// retention allowed on each kind of repository. Unspecified means zero
	// day: nothing looser is allowed by default.
	PrivateRepoRetention Retention
	PublicRepoRetention  Retention
	// SpendCapBps is the per-run spend cap as a share of the model's
	// monthly allowance, in basis points (500 = 5%). Zero means no cap.
	SpendCapBps int
}

// Models are the profile's models, preferred first.
func (p Profile) Models() []Model {
	out := []Model{p.Preferred}
	if p.Alternate != nil {
		out = append(out, *p.Alternate)
	}
	return out
}

// ErrRefused marks a run the profile does not allow.
var ErrRefused = errors.New("refused by the model profile")

func refused(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

// Choose returns the profile's model with id; "" is the preferred model. A
// model outside the profile is refused.
func (p Profile) Choose(id string) (Model, error) {
	if id == "" {
		return p.Preferred, nil
	}
	for _, m := range p.Models() {
		if m.ID == id {
			return m, nil
		}
	}
	return Model{}, refused("model %q is not in the %s profile", id, p.Slug)
}

// Prior is an earlier run on the same ticket.
type Prior struct {
	Role   string
	Model  string
	Family string
}

// Check is everything Check decides on.
type Check struct {
	Profile Profile
	Model   Model
	// Private says the run's repository is private. When it isn't known,
	// callers pass true: the stricter rule applies.
	Private bool
	// Prior are the other runs on the run's ticket.
	Prior []Prior
	// Day is today, for agreement retention.
	Day time.Time
}

// Allow returns nil when the run may start, or an error wrapping
// ErrRefused that says why not:
//   - the model's family must be one the profile allows;
//   - a contributor model is never allowed, and the model's retention must
//     be at least as strict as the profile allows for the repository
//     (zero day on a private repository);
//   - no earlier run on the ticket by a role the profile is independent of
//     may have used the same family.
func (c Check) Allow() error {
	p, m := c.Profile, c.Model
	if len(p.AllowedFamilies) > 0 && !slices.Contains(p.AllowedFamilies, m.Family) {
		return refused("model %s is family %q; the %s profile allows %v", m.ID, m.Family, p.Slug, p.AllowedFamilies)
	}
	ret := m.EffectiveRetention(c.Day)
	if ret == RetentionContributor || ret == RetentionUnspecified {
		return refused("model %s has %s retention, which is never allowed", m.ID, ret)
	}
	want, kind := p.PublicRepoRetention, "public"
	if c.Private {
		want, kind = p.PrivateRepoRetention, "private"
	}
	if want == RetentionUnspecified {
		want = RetentionZeroDay
	}
	if c.Private && want > RetentionZeroDay {
		// Private repositories are zero day whatever a profile says.
		want = RetentionZeroDay
	}
	if ret > want {
		return refused("model %s has %s retention; a %s repository needs %s", m.ID, ret, kind, want)
	}
	for _, prior := range c.Prior {
		if slices.Contains(p.IndependentOf, prior.Role) && prior.Family == m.Family {
			return refused("model %s is family %q, the same as the %s run on this ticket (%s); the %s must use a different family",
				m.ID, m.Family, prior.Role, prior.Model, p.Slug)
		}
	}
	return nil
}

// CapUSD is the per-run spend cap in dollars for a model whose monthly
// allowance is allowanceUSD. Zero means no cap.
func (p Profile) CapUSD(allowanceUSD float64) float64 {
	if p.SpendCapBps <= 0 {
		return 0
	}
	return allowanceUSD * float64(p.SpendCapBps) / 10000
}

// Source gives the model profile for a role.
type Source interface {
	ModelProfile(ctx context.Context, role string) (Profile, error)
}

// Role slugs with a built-in profile.
const (
	RoleBuilder   = "builder"
	RoleInspector = "inspector"
)

// Builder is the builder profile as Honeybee seeds it.
func Builder() Profile {
	return Profile{
		Slug:                 RoleBuilder,
		Tier:                 TierCapable,
		Preferred:            Model{ID: "opencode-go/qwen3.8-max", Family: "qwen", Retention: RetentionZeroDay},
		Alternate:            &Model{ID: "opencode-go/qwen3.7-plus", Family: "qwen", Retention: RetentionZeroDay},
		PrivateRepoRetention: RetentionZeroDay,
		PublicRepoRetention:  RetentionZeroDay,
		SpendCapBps:          500,
	}
}

// Inspector is the inspector profile as Honeybee seeds it: a different
// family from the builder's.
func Inspector() Profile {
	return Profile{
		Slug:                 RoleInspector,
		Tier:                 TierCapable,
		Preferred:            Model{ID: "opencode-go/glm-5.3", Family: "glm", Retention: RetentionZeroDay},
		Alternate:            &Model{ID: "opencode-go/kimi-k3", Family: "kimi", Retention: RetentionZeroDay},
		IndependentOf:        []string{RoleBuilder},
		PrivateRepoRetention: RetentionZeroDay,
		PublicRepoRetention:  RetentionZeroDay,
		SpendCapBps:          500,
	}
}

// Builtin serves Builder and Inspector. An empty role is a builder run.
type Builtin struct{}

var _ Source = Builtin{}

func (Builtin) ModelProfile(_ context.Context, role string) (Profile, error) {
	switch role {
	case "", RoleBuilder:
		return Builder(), nil
	case RoleInspector:
		return Inspector(), nil
	}
	return Profile{}, fmt.Errorf("modelprofile: no model profile for role %q", role)
}

// Static serves one profile for every role.
type Static Profile

func (s Static) ModelProfile(context.Context, string) (Profile, error) { return Profile(s), nil }

// Visibility says whether a repository is private.
type Visibility interface {
	Private(ctx context.Context, repoURL string) (bool, error)
}

// AssumePrivate treats every repository as private, so the strictest
// retention rule applies until a real lookup is wired.
type AssumePrivate struct{}

func (AssumePrivate) Private(context.Context, string) (bool, error) { return true, nil }
