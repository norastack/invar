package engine

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strings"
)

// CodeMapResult reports the content revision, not a Git SHA. It describes the saved map, not work in progress.
type CodeMapResult struct {
	Incomplete []string                `json:"incompletePackages,omitempty"`
	Excluded   []string                `json:"excludedFiles,omitempty"`
	Roots      []string                `json:"roots,omitempty"`
	Relations  []RelationHit           `json:"relations"`
	Truncated  bool                    `json:"truncated,omitempty"`
	Root       string                  `json:"root"`
	IndexPath  string                  `json:"indexPath"`
	Revision   string                  `json:"revision"`
	Areas      map[string]int          `json:"areas,omitempty"`
	Files      int                     `json:"files"`
	Total      int                     `json:"total"`
	Hits       []CodeHit               `json:"hits"`
	Packages   map[string]PackageLinks `json:"packages,omitempty"`
}

// CodeHit locates a declaration or a matched file, never the body of a function.
type CodeHit struct {
	ID        string   `json:"id,omitempty"`
	File      string   `json:"file"`
	Line      int      `json:"line"`
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Signature string   `json:"signature,omitempty"`
	Features  []string `json:"features,omitempty"`
	rank      int
}

// PackageLinks describes internal imports, not runtime callers.
type PackageLinks struct {
	Imports    []string `json:"imports,omitempty"`
	ImportedBy []string `json:"importedBy,omitempty"`
	Tests      []string `json:"tests,omitempty"`
}

func (r *CodeMapResult) search(index *codeIndex, query string, limit int) {
	query = strings.ToLower(strings.TrimSpace(query))
	r.Hits = []CodeHit{}
	dirs := map[string]bool{}
	for file := range index.Files {
		dirs[path.Dir(file)] = true
	}
	// For an empty query, give the client a compact starting inventory even
	// when the list of hits is truncated. Count package directories, not files.
	if query == "" {
		r.Areas = map[string]int{}
		for dir := range dirs {
			parts := strings.SplitN(dir, "/", 3)
			group := parts[0]
			if len(parts) > 1 && (group == "cmd" || group == "internal" || group == "pkg") {
				group += "/" + parts[1]
			}
			r.Areas[group]++
		}
	}
	for _, file := range slices.Sorted(maps.Keys(index.Files)) {
		entry := index.Files[file]
		matches := entry.Features
		byFeature := slices.ContainsFunc(matches, func(id string) bool { return strings.Contains(strings.ToLower(id), query) })
		penalty := 0
		if strings.HasSuffix(file, "_test.go") {
			penalty = 1
		}
		if byFeature || strings.Contains(strings.ToLower(file), query) {
			r.Hits = append(r.Hits, CodeHit{File: file, Line: 1, Kind: "file", Name: entry.Package, Features: matches, rank: 4 + penalty})
		}
		if query == "" {
			continue
		}
		for _, s := range index.Symbols[file] {
			name := strings.ToLower(s.Name)
			if strings.Contains(query, "::") {
				name = strings.ToLower(s.ID)
			}
			if !strings.Contains(name, query) && !strings.EqualFold(file, query) {
				continue
			}
			rank := 2
			if name == query || strings.HasSuffix(name, "."+query) {
				rank = 0
			}
			r.Hits = append(r.Hits, CodeHit{ID: s.ID, File: file, Line: s.Line, Kind: s.Kind, Name: s.Name, Signature: s.Signature, Features: matches, rank: rank + penalty})
		}
	}
	slices.SortStableFunc(r.Hits, func(a, b CodeHit) int { return cmp.Compare(a.rank, b.rank) })
	r.Total = len(r.Hits)
	r.Hits = r.Hits[:min(limit, r.Total)]
	r.Packages = map[string]PackageLinks{}
	for _, hit := range r.Hits {
		r.Packages[path.Dir(hit.File)] = index.Dependencies[path.Dir(hit.File)]
	}
}
