package modelprofile_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"

	"github.com/holmes89/grey-seal/lib/greyseal/agent/modelprofile"
)

type ProfileSuite struct {
	suite.Suite
	day time.Time
}

func TestProfileSuite(t *testing.T) { suite.Run(t, new(ProfileSuite)) }

func (s *ProfileSuite) SetupTest() { s.day = time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC) }

func (s *ProfileSuite) TestBuiltin() {
	b, err := modelprofile.Builtin{}.ModelProfile(context.Background(), "")
	s.Require().NoError(err)
	s.Equal("builder", b.Slug)
	s.Equal("opencode-go/qwen3.8-max", b.Preferred.ID)
	s.Equal(500, b.SpendCapBps)
	in, err := modelprofile.Builtin{}.ModelProfile(context.Background(), "inspector")
	s.Require().NoError(err)
	s.Equal([]string{"builder"}, in.IndependentOf)
	s.NotEqual(b.Preferred.Family, in.Preferred.Family)
	s.NotEqual(b.Preferred.Family, in.Alternate.Family)
	_, err = modelprofile.Builtin{}.ModelProfile(context.Background(), "deployer")
	s.Error(err)
}

func (s *ProfileSuite) TestChoose() {
	b := modelprofile.Builder()
	m, err := b.Choose("")
	s.Require().NoError(err)
	s.Equal(b.Preferred, m)
	m, err = b.Choose("opencode-go/qwen3.7-plus")
	s.Require().NoError(err)
	s.Equal("qwen", m.Family)
	_, err = b.Choose("opencode-go/kimi-k3")
	s.ErrorIs(err, modelprofile.ErrRefused)
}

func (s *ProfileSuite) TestEffectiveRetention() {
	m := modelprofile.Model{Retention: modelprofile.RetentionAgreement, RetentionUntil: "2027-01-15"}
	s.Equal(modelprofile.RetentionAgreement, m.EffectiveRetention(s.day), "the last day still counts")
	s.Equal(modelprofile.RetentionStandard, m.EffectiveRetention(s.day.Add(24*time.Hour)))
	m.RetentionUntil = "not a date"
	s.Equal(modelprofile.RetentionStandard, m.EffectiveRetention(s.day))
	s.Equal(modelprofile.RetentionZeroDay, modelprofile.Model{Retention: modelprofile.RetentionZeroDay}.EffectiveRetention(s.day))
}

func (s *ProfileSuite) check(p modelprofile.Profile, m modelprofile.Model, private bool, prior ...modelprofile.Prior) error {
	return modelprofile.Check{Profile: p, Model: m, Private: private, Prior: prior, Day: s.day}.Allow()
}

func (s *ProfileSuite) TestRetentionRules() {
	p := modelprofile.Builder()
	p.PublicRepoRetention = modelprofile.RetentionStandard
	zero := modelprofile.Model{ID: "z", Family: "qwen", Retention: modelprofile.RetentionZeroDay}
	std := modelprofile.Model{ID: "s", Family: "qwen", Retention: modelprofile.RetentionStandard}
	contrib := modelprofile.Model{ID: "c", Family: "qwen", Retention: modelprofile.RetentionContributor}
	unset := modelprofile.Model{ID: "u", Family: "qwen"}

	s.NoError(s.check(p, zero, true))
	s.ErrorContains(s.check(p, std, true), "a private repository needs zero_day")
	s.NoError(s.check(p, std, false))
	s.ErrorContains(s.check(p, contrib, false), "never allowed")
	s.ErrorContains(s.check(p, unset, false), "never allowed")

	// A profile can't loosen the private rule.
	p.PrivateRepoRetention = modelprofile.RetentionStandard
	s.ErrorIs(s.check(p, std, true), modelprofile.ErrRefused)
	// Unspecified means zero day.
	p.PublicRepoRetention = modelprofile.RetentionUnspecified
	s.ErrorIs(s.check(p, std, false), modelprofile.ErrRefused)
}

func (s *ProfileSuite) TestFamilies() {
	in := modelprofile.Inspector()
	glm := in.Preferred
	s.NoError(s.check(in, glm, true))
	s.NoError(s.check(in, glm, true, modelprofile.Prior{Role: "builder", Model: "opencode-go/qwen3.8-max", Family: "qwen"}))
	s.ErrorContains(s.check(in, glm, true, modelprofile.Prior{Role: "builder", Model: "opencode-go/glm-5.4", Family: "glm"}),
		`the same as the builder run on this ticket (opencode-go/glm-5.4)`)
	// Only the roles it is independent of count: an earlier inspector on
	// the same family is fine.
	s.NoError(s.check(in, glm, true, modelprofile.Prior{Role: "inspector", Family: "glm"}))

	in.AllowedFamilies = []string{"kimi"}
	s.ErrorContains(s.check(in, glm, true), `family "glm"; the inspector profile allows [kimi]`)
}

func (s *ProfileSuite) TestCapUSD() {
	b := modelprofile.Builder()
	s.InDelta(3.0, b.CapUSD(60), 1e-9)
	b.SpendCapBps = 0
	s.Zero(b.CapUSD(60))
}
