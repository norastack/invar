// Package feature resolves FeatureMap ownership and computes reverse-dependency
// blast radius from modified files across the ProjectGraph IR.
package feature

import (
	"path/filepath"
	"sort"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/convention/check"
	"github.com/norastack/invar/pkg/ir"
)

// AffectedFeature describes a feature impacted either directly by file edits or
// transitively via reverse dependency edges in the ProjectGraph.
type AffectedFeature struct {
	Feature     compiler.FeatureEntry `json:"feature"`
	Reason      string                `json:"reason"` // direct | reverse-dependency
	MatchedUnit string                `json:"matchedUnit,omitempty"`
}

// AnalyzeAffected determines which features in bundle.Features are impacted by changedFiles.
// When changedFiles is empty and includeAllWhenClean is true, all declared features are returned.
func AnalyzeAffected(bundle *compiler.CompiledBundle, pg *ir.ProjectGraph, changedFiles []string, includeAllWhenClean bool) []AffectedFeature {
	if bundle == nil || bundle.Features == nil || len(bundle.Features.Spec.Features) == 0 {
		return nil
	}
	feats := bundle.Features.Spec.Features
	if len(changedFiles) == 0 {
		if !includeAllWhenClean {
			return nil
		}
		out := make([]AffectedFeature, 0, len(feats))
		for _, f := range feats {
			out = append(out, AffectedFeature{Feature: f, Reason: "full-scope"})
		}
		return out
	}

	// 1. Direct file/dir matches + seed changed unit RelDirs
	changedDirs := make(map[string]bool)
	for _, cf := range changedFiles {
		norm := filepath.ToSlash(cf)
		dir := filepath.ToSlash(filepath.Dir(norm))
		if dir != "." && dir != "" {
			changedDirs[dir] = true
		}
	}

	// 2. Reverse-dependency BFS over ProjectGraph (if pkg A changed and pkg B imports A, B is impacted!)
	impactedDirs := make(map[string]bool)
	var queue []string
	for d := range changedDirs {
		impactedDirs[d] = true
		queue = append(queue, d)
	}
	if pg != nil {
		revAdj := make(map[string][]string)
		for _, e := range pg.Edges {
			if !e.IsExternal && !e.IsStdlib && e.FromRelDir != "" && e.ToRelDir != "" {
				revAdj[e.ToRelDir] = append(revAdj[e.ToRelDir], e.FromRelDir)
			}
		}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, dependent := range revAdj[cur] {
				if !impactedDirs[dependent] {
					impactedDirs[dependent] = true
					queue = append(queue, dependent)
				}
			}
		}
	}

	return MatchImpact(bundle, changedFiles, impactedDirs)
}

// MatchImpact matches actual changed paths and previously computed package
// impact, including removed edges from earlier snapshots.
func MatchImpact(bundle *compiler.CompiledBundle, changedFiles []string, impactedDirs map[string]bool) []AffectedFeature {
	if bundle == nil || bundle.Features == nil {
		return nil
	}
	var out []AffectedFeature
	for _, feat := range bundle.Features.Spec.Features {
		directHit := ""
		for _, cf := range changedFiles {
			if check.MatchAnyGlob(feat.Owners, filepath.ToSlash(cf)) || check.MatchAnyGlob(feat.Entrypoints, filepath.ToSlash(cf)) {
				directHit = filepath.ToSlash(cf)
				break
			}
		}
		if directHit != "" {
			out = append(out, AffectedFeature{Feature: feat, Reason: "direct", MatchedUnit: directHit})
			continue
		}

		// Check transitive impacted unit directories against feature owners & entrypoints
		transHit := ""
		patterns := append([]string(nil), feat.Owners...)
		patterns = append(patterns, feat.Entrypoints...)
		dirs := make([]string, 0, len(impactedDirs))
		for d := range impactedDirs {
			dirs = append(dirs, d)
		}
		sort.Strings(dirs)
		for _, d := range dirs {
			if check.MatchAnyGlob(patterns, d) || check.MatchAnyGlob(patterns, d+"/file.go") {
				transHit = d
				break
			}
		}
		if transHit != "" {
			out = append(out, AffectedFeature{Feature: feat, Reason: "reverse-dependency", MatchedUnit: transHit})
		}
	}
	return out
}
