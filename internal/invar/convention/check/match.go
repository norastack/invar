// Package check coordinates T1 pre-write, T2 per-edit, and T3 completion
// invariant evaluation across the Universal Architecture IR.
package check

import (
	"path"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// MatchGlob matches a slash-normalized relative path or package/import path against a doublestar pattern.
// Importantly, "foo/bar/**" matches both "foo/bar" itself AND "foo/bar/baz...", preventing the classic
// Go package directory vs subpackage mismatch.
func MatchGlob(pattern, target string) bool {
	p := strings.TrimPrefix(strings.TrimSpace(pattern), "./")
	t := strings.TrimPrefix(strings.TrimSpace(target), "./")
	if p == "" {
		return false
	}
	if p == "..." || p == "**" || p == "**/*" {
		return true
	}
	if strings.HasSuffix(p, "/...") {
		p = strings.TrimSuffix(p, "/...") + "/**"
	}
	if p == t {
		return true
	}
	if strings.HasSuffix(p, "/**") {
		base := strings.TrimSuffix(p, "/**")
		if t == base || strings.HasPrefix(t, base+"/") {
			return true
		}
	}
	if strings.HasSuffix(p, "/*") {
		base := strings.TrimSuffix(p, "/*")
		if path.Dir(t) == base {
			return true
		}
	}
	ok, err := doublestar.Match(p, t)
	return err == nil && ok
}

// MatchAnyGlob reports whether target matches at least one pattern in patterns.
func MatchAnyGlob(patterns []string, target string) bool {
	for _, p := range patterns {
		if MatchGlob(p, target) {
			return true
		}
	}
	return false
}
