package check

import (
	"sort"
	"strings"

	"github.com/norastack/invar/internal/invar/compiler"
)

// LocateComponentRing resolves the owning component and most specific matching ring
// for relDir (exact path matches outrank wildcard patterns; excludePaths take precedence).
func LocateComponentRing(arch *compiler.ArchitectureMap, relDir string) (*compiler.ComponentSpec, string, *compiler.RingSpec) {
	if arch == nil {
		return nil, "", nil
	}
	for i := range arch.Spec.Components {
		comp := &arch.Spec.Components[i]
		if relDir != comp.Root && !strings.HasPrefix(relDir, comp.Root+"/") && !MatchGlob(comp.Root, relDir) {
			continue
		}
		var matchedName string
		var matchedSpec *compiler.RingSpec
		bestScore := -1
		ringNames := make([]string, 0, len(comp.Rings))
		for rn := range comp.Rings {
			ringNames = append(ringNames, rn)
		}
		sort.Strings(ringNames)
		for _, rn := range ringNames {
			rs := comp.Rings[rn]
			if MatchAnyGlob(rs.ExcludePaths, relDir) {
				continue
			}
			for _, pat := range rs.Paths {
				if MatchGlob(pat, relDir) {
					score := len(strings.TrimSuffix(pat, "/**")) * 2
					if !strings.Contains(pat, "*") {
						score += 1000
					}
					if score > bestScore {
						bestScore = score
						matchedName = rn
						rsCopy := rs
						matchedSpec = &rsCopy
					}
				}
			}
		}
		return comp, matchedName, matchedSpec
	}
	return nil, "", nil
}

// IsFormalRing reports whether relDir resolves to a ring opted into formal.engine == engine.
func IsFormalRing(arch *compiler.ArchitectureMap, relDir, engine string) bool {
	_, _, rs := LocateComponentRing(arch, relDir)
	return rs != nil && rs.Formal != nil && rs.Formal.Engine == engine
}

// IsLeanDirectiveComment reports whether a trimmed Go comment uses the exact directive prefix "//lean:".
func IsLeanDirectiveComment(txt string) bool {
	return strings.HasPrefix(strings.TrimSpace(txt), "//lean:")
}

// IsLeanTrustedComment reports whether a Go comment is a "//lean:trusted" directive.
func IsLeanTrustedComment(txt string) bool {
	s := strings.TrimSpace(txt)
	if !strings.HasPrefix(s, "//lean:trusted") {
		return false
	}
	rest := s[len("//lean:trusted"):]
	return rest == "" || rest[0] == ' ' || rest[0] == '\t' || rest[0] == ':'
}
