package manifest

import (
	"fmt"
	"strings"

	"github.com/dymmer-code/dymploy/internal/provider"
)

// Matches reports whether the manifest should run for ev. When it should not, it returns false
// along with a human-readable reason for the job log.
func (m *Manifest) Matches(ev provider.Event) (bool, string) {
	if m.On == nil {
		return true, ""
	}
	t := m.On
	if len(t.Branches) > 0 || len(t.Tags) > 0 {
		switch {
		case ev.Branch != "":
			if len(t.Branches) == 0 {
				return false, fmt.Sprintf("branch %q does not match (only tags configured)", ev.Branch)
			}
			if !matchPatternList(t.Branches, ev.Branch) {
				return false, fmt.Sprintf("branch %q does not match on.branches", ev.Branch)
			}
		case ev.Tag != "":
			if len(t.Tags) == 0 {
				return false, fmt.Sprintf("tag %q does not match (only branches configured)", ev.Tag)
			}
			if !matchPatternList(t.Tags, ev.Tag) {
				return false, fmt.Sprintf("tag %q does not match on.tags", ev.Tag)
			}
		default:
			if len(t.Branches) > 0 || len(t.Tags) > 0 {
				return false, "event has no branch or tag"
			}
		}
	}
	if len(t.Paths) > 0 && ev.HasFileList {
		if !anyPathMatches(t.Paths, ev.ChangedPaths()) {
			return false, "no changed files match on.paths"
		}
	}
	return true, ""
}

func matchPatternList(patterns []string, value string) bool {
	hasPositive := false
	matched := false
	for _, p := range patterns {
		if strings.HasPrefix(p, "!") {
			if MatchGlob(strings.TrimPrefix(p, "!"), value) {
				matched = false
			}
			continue
		}
		hasPositive = true
		if MatchGlob(p, value) {
			matched = true
		}
	}
	if !hasPositive {
		// Exclusion-only list: match unless excluded above.
		for _, p := range patterns {
			if MatchGlob(strings.TrimPrefix(p, "!"), value) {
				return false
			}
		}
		return true
	}
	return matched
}

func anyPathMatches(patterns, files []string) bool {
	for _, f := range files {
		if matchPatternList(patterns, f) {
			return true
		}
	}
	return false
}

// MatchGlob matches value against a glob pattern supporting *, **, and ?.
// A single * or ? does not cross '/'; ** matches zero or more path segments.
func MatchGlob(pattern, value string) bool {
	return matchSegments(splitPattern(pattern), splitPath(value))
}

func splitPattern(p string) []string {
	if p == "" {
		return nil
	}
	return strings.Split(strings.TrimPrefix(p, "./"), "/")
}

func splitPath(v string) []string {
	if v == "" {
		return nil
	}
	return strings.Split(strings.TrimPrefix(v, "./"), "/")
}

func matchSegments(pat, val []string) bool {
	if len(pat) == 0 {
		return len(val) == 0
	}
	if pat[0] == "**" {
		// ** matches zero or more segments
		for i := 0; i <= len(val); i++ {
			if matchSegments(pat[1:], val[i:]) {
				return true
			}
		}
		return false
	}
	if len(val) == 0 {
		return false
	}
	if !matchSegment(pat[0], val[0]) {
		return false
	}
	return matchSegments(pat[1:], val[1:])
}

func matchSegment(pat, val string) bool {
	if pat == "*" {
		return true
	}
	pi, vi := 0, 0
	starIdx, matchIdx := -1, 0
	for vi < len(val) {
		switch {
		case pi < len(pat) && (pat[pi] == '?' || pat[pi] == val[vi]):
			pi++
			vi++
		case pi < len(pat) && pat[pi] == '*':
			starIdx = pi
			matchIdx = vi
			pi++
		case starIdx != -1:
			pi = starIdx + 1
			matchIdx++
			vi = matchIdx
		default:
			return false
		}
	}
	for pi < len(pat) && pat[pi] == '*' {
		pi++
	}
	return pi == len(pat)
}
