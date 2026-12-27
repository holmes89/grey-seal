package policy

import (
	"fmt"
	"slices"
	"strings"
)

// shellSeparators split a command line into the commands it runs. Each must
// be allowed on its own.
var shellSeparators = []string{"&&", "||", ";", "|", "&", "\n"}

// deniedArgs are arguments no allowlist entry covers: skipping hooks, and go
// test running an arbitrary program.
var deniedArgs = []string{"--no-verify", "-exec", "-toolexec"}

// CheckCommand decides a shell command line against the allowlist.
//
// The line is split on shell separators (&&, ||, ;, |, &, newlines) and
// every command in it must be allowed: an allowlist entry allows itself and
// itself followed by more arguments, compared word by word. Command
// substitution, process substitution and redirection other than 2>&1 are
// refused outright, since they can run or write what the allowlist doesn't
// see. The split ignores quoting, so a quoted separator ("-run 'A|B'") is
// refused rather than allowed: the gate errs on the side of saying no.
func CheckCommand(p RunPolicy, line string) Decision {
	line = strings.TrimSpace(line)
	if line == "" {
		return refuse("empty command")
	}
	for _, bad := range []string{"`", "$(", "<(", ">("} {
		if strings.Contains(line, bad) {
			return refuse("command %q uses %s", line, bad)
		}
	}
	// 2>&1 is the one redirection allowed: it writes nothing to disk.
	stripped := strings.ReplaceAll(line, "2>&1", " ")
	if strings.ContainsAny(stripped, "<>") {
		return refuse("command %q redirects to or from a file", line)
	}
	cmds := []string{stripped}
	for _, sep := range shellSeparators {
		var next []string
		for _, c := range cmds {
			next = append(next, strings.Split(c, sep)...)
		}
		cmds = next
	}
	for _, c := range cmds {
		words := strings.Fields(c)
		if len(words) == 0 {
			continue
		}
		if d := checkWords(p, words); !d.Allow {
			return d
		}
	}
	return allow()
}

func checkWords(p RunPolicy, words []string) Decision {
	cmd := strings.Join(words, " ")
	for _, w := range words {
		for _, d := range deniedArgs {
			if w == d || strings.HasPrefix(w, d+"=") {
				return refuse("command %q: %s is never allowed", cmd, d)
			}
		}
	}
	if len(words) > 2 && words[0] == "git" && words[1] == "commit" && slices.Contains(words[2:], "-n") {
		return refuse("command %q: -n skips the commit hooks", cmd)
	}
	for _, e := range p.CommandAllowlist {
		e = strings.Join(strings.Fields(e), " ")
		if e != "" && (cmd == e || strings.HasPrefix(cmd, e+" ")) {
			return allow()
		}
	}
	return refuse("command %q is not on the %s allowlist", cmd, policyName(p))
}

func policyName(p RunPolicy) string {
	if p.Slug == "" {
		return "run policy's"
	}
	return fmt.Sprintf("%s policy's", p.Slug)
}
