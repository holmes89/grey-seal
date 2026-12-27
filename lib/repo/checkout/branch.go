package checkout

import (
	"fmt"
	"regexp"
	"strings"
)

// Ticket is the part of a Rabbit ticket that names its branch. Branch is the
// ticket's own branch field; when it is empty the branch is built from
// Prefix, Slug and Index as PREFIX/slug/<index>.
type Ticket struct {
	Branch string
	Prefix string
	Slug   string
	Index  int
}

// BranchFor returns the branch a run works on: the ticket's branch, or
// PREFIX/slug/<index>, or agent/<runUUID> for a run without a ticket.
func BranchFor(t *Ticket, runUUID string) (string, error) {
	var branch string
	switch {
	case t != nil && t.Branch != "":
		branch = t.Branch
	case t != nil && t.Prefix != "" && t.Slug != "" && t.Index > 0:
		branch = fmt.Sprintf("%s/%s/%d", t.Prefix, t.Slug, t.Index)
	case runUUID != "":
		branch = "agent/" + runUUID
	default:
		return "", fmt.Errorf("no ticket branch and no run uuid")
	}
	if err := ValidBranch(branch); err != nil {
		return "", err
	}
	return branch, nil
}

var branchSegment = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// ValidBranch accepts a conservative subset of git branch names: slash
// separated segments of letters, digits, '.', '_' and '-', none starting with
// '.' or '-', none ending in ".lock", and no "..". Anything that would need
// quoting on a command line or could be read as an option is refused.
func ValidBranch(b string) error {
	if b == "" || len(b) > 200 {
		return fmt.Errorf("branch %q: empty or too long", b)
	}
	if strings.Contains(b, "..") {
		return fmt.Errorf("branch %q: contains a double dot", b)
	}
	for _, seg := range strings.Split(b, "/") {
		if !branchSegment.MatchString(seg) || strings.HasSuffix(seg, ".lock") || strings.HasSuffix(seg, ".") {
			return fmt.Errorf("branch %q: invalid segment %q", b, seg)
		}
	}
	if b == "HEAD" {
		return fmt.Errorf("branch %q: reserved", b)
	}
	return nil
}
