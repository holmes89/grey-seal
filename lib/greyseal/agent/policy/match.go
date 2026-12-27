package policy

import (
	"path"
	"strings"
)

// Match reports whether the slash-separated, checkout-relative path rel
// matches glob. A "**" segment matches any number of segments, none
// included; other segments match as path.Match does ("*", "?", classes),
// never across a "/". A malformed segment matches nothing.
func Match(glob, rel string) bool {
	rel = strings.Trim(path.Clean("/"+rel), "/")
	return matchSegments(strings.Split(glob, "/"), splitPath(rel))
}

func splitPath(rel string) []string {
	if rel == "" {
		return nil
	}
	return strings.Split(rel, "/")
}

func matchSegments(glob, segs []string) bool {
	for len(glob) > 0 {
		g := glob[0]
		if g == "**" {
			rest := glob[1:]
			for i := 0; i <= len(segs); i++ {
				if matchSegments(rest, segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		ok, err := path.Match(g, segs[0])
		if err != nil || !ok {
			return false
		}
		glob, segs = glob[1:], segs[1:]
	}
	return len(segs) == 0
}
