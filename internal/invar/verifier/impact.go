package verifier

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/feature"
	"github.com/norastack/invar/internal/invar/fsx"
)

// Impact is a selection, never evidence that the commands have passed.
type Impact struct {
	Packages []string          `json:"packages"`
	Unit     []string          `json:"unit"`
	Race     []string          `json:"race"`
	Features []string          `json:"features"`
	Commands [][]string        `json:"commands"`
	Reasons  map[string]string `json:"reasons"`
}

type listPackage struct {
	Dir, ImportPath, ForTest                    string
	Match                                       []string
	Imports, TestImports, XTestImports          []string
	EmbedFiles, TestEmbedFiles, XTestEmbedFiles []string
	Error                                       *struct{ Err string }
	DepsErrors                                  []struct{ Err string }
}

type impactGraph struct {
	reverse    map[string][]string
	tests      map[string][]string
	owners     map[string][]string
	testOwners map[string][]string
	dirs       map[string]bool
}

// Add edges within each revision before unioning by relative directory. This
// preserves removed imports, test-only imports and renamed module paths.
func (g *impactGraph) add(ctx context.Context, root string) (map[string]bool, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve impact root: %w", err)
	}
	// Go resolves TestEmbedFiles only with -test. Keep the original package
	// and exclude synthesized test mains and per-test package variants.
	const fields = "Dir,ImportPath,Match,ForTest,Imports,TestImports,XTestImports,EmbedFiles,TestEmbedFiles,XTestEmbedFiles,Error,DepsErrors"
	cmd := exec.CommandContext(ctx, resolveGoBinary(), "list", "-mod=readonly", "-test", "-json="+fields, "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list in %s: %w (%s)", root, err, stderr.String())
	}
	entries := map[string]listPackage{}
	names := map[string]string{}
	dirs := map[string]bool{}
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var entry listPackage
		if err := dec.Decode(&entry); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("decode go list: %w", err)
		}
		if entry.ForTest != "" || len(entry.Match) == 0 {
			continue
		}
		rel, err := filepath.Rel(root, entry.Dir)
		if err != nil || !filepath.IsLocal(rel) || entry.Error != nil || len(entry.DepsErrors) > 0 || entry.ImportPath == "" {
			return nil, fmt.Errorf("incomplete graph for %s: %v %v", entry.Dir, entry.Error, entry.DepsErrors)
		}
		dir := filepath.ToSlash(rel)
		entries[dir] = entry
		names[entry.ImportPath] = dir
		dirs[dir], g.dirs[dir] = true, true
		for idx, files := range [][]string{entry.EmbedFiles, entry.TestEmbedFiles, entry.XTestEmbedFiles} {
			owners := g.owners
			if idx > 0 {
				owners = g.testOwners
			}
			for _, name := range files {
				key := path.Join(dir, name)
				owners[key] = append(owners[key], dir)
			}
		}
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("no packages in %s", root)
	}
	for dir, entry := range entries {
		for i, imports := range [][]string{entry.Imports, entry.TestImports, entry.XTestImports} {
			edges := g.reverse
			if i > 0 {
				edges = g.tests
			}
			for _, name := range imports {
				if target, ok := names[name]; ok {
					edges[target] = append(edges[target], dir)
				}
			}
		}
	}
	return dirs, nil
}

func sharedInput(name string) bool {
	switch name {
	case "go.mod", "go.sum", "go.work", "go.work.sum", "Makefile":
		return true
	}
	return strings.HasPrefix(name, ".invar/") || strings.HasSuffix(name, ".proto") ||
		strings.HasPrefix(name, "generators/") || strings.HasPrefix(name, ".github/")
}

func documentation(name string) bool {
	// Only the receipt is non-executable metadata. NoraFlow checks its contents
	// separately. Keep unknown sibling paths subject to normal impact checks.
	return name == ".noraflow/delivery.json" ||
		strings.HasPrefix(name, "docs/") || strings.HasPrefix(name, "openspec/") ||
		strings.HasPrefix(name, ".claude/") || strings.HasPrefix(name, ".cursor/") ||
		strings.HasPrefix(name, "githooks/") || name == ".mcp.json" || name == ".gitignore" ||
		name == "LICENSE" || (path.Dir(name) == "." && strings.HasSuffix(name, ".md"))
}

// SelectImpact targets a single Go module with a trusted FeatureMap. Unknown
// inputs, including paths belonging to unsupported build contexts, fail closed.
func SelectImpact(ctx context.Context, bundle *compiler.CompiledBundle, before []string, root string, changed []string) (Impact, error) {
	r := Impact{Reasons: map[string]string{}}
	if len(before) == 0 || len(changed) == 0 {
		return r, fmt.Errorf("missing baseline or empty PR")
	}
	g := impactGraph{
		reverse: map[string][]string{}, tests: map[string][]string{},
		owners: map[string][]string{}, testOwners: map[string][]string{}, dirs: map[string]bool{},
	}
	for _, base := range before {
		if _, err := g.add(ctx, base); err != nil {
			return r, err
		}
	}
	current, err := g.add(ctx, root)
	if err != nil {
		return r, err
	}
	seen := map[string]bool{}
	// Tests of B may import A without B itself importing A. A change
	// in A should run B's tests without propagating through B's callers.
	testOnly := map[string]string{}
	var queue []string
	seed := func(dir, reason string) {
		if !seen[dir] {
			seen[dir] = true
			queue = append(queue, dir)
			r.Reasons["package:"+dir] = reason
		}
	}
	all := false
	for _, name := range changed {
		if name == "." || !fs.ValidPath(name) {
			return r, fmt.Errorf("invalid path %q", name)
		}
		dir := path.Dir(name)
		// A path can be both an embedded asset and a compilable Go file.
		for _, owner := range g.owners[name] {
			seed(owner, "embedded "+name)
		}
		for _, owner := range g.testOwners[name] {
			testOnly[owner] = "test asset " + name
		}
		embedded := len(g.owners[name])+len(g.testOwners[name]) > 0
		switch {
		case sharedInput(name):
			all = true
			r.Reasons[name] = "shared input: module and features"
		case strings.Contains(name, "/testdata/") && !embedded:
			owner, _, _ := strings.Cut(name, "/testdata/")
			if !g.dirs[owner] {
				return r, fmt.Errorf("no fixture owner for %q", name)
			}
			testOnly[owner] = "fixture " + name
			r.Reasons[name] = "test fixture"
		case strings.HasSuffix(name, ".go") && (!embedded || g.dirs[dir]):
			if !g.dirs[dir] {
				return r, fmt.Errorf("no Go package for %q", name)
			}
			if strings.HasSuffix(name, "_test.go") {
				testOnly[dir] = "test " + name
			} else {
				seed(dir, "changed "+name)
			}
			r.Reasons[name] = "Go source or test"
		case embedded:
			r.Reasons[name] = "embedded input"
		default:
			// Require a real direct mapping, not a guessed sibling path.
			matches := feature.MatchImpact(bundle, []string{name}, nil)
			if len(matches) == 0 {
				if !documentation(name) {
					return r, fmt.Errorf("no input mapping for %q", name)
				}
				r.Reasons[name] = "documentation or tooling: static checks only"
				continue
			}
			for _, af := range matches {
				if !hasPRVerifier(af.Feature) {
					return r, fmt.Errorf("feature %s maps %q but has no PR verifier", af.Feature.ID, name)
				}
			}
			r.Reasons[name] = "feature input"
		}
	}
	if all {
		for dir := range current {
			seed(dir, "shared input")
		}
	}

	for i := 0; i < len(queue); i++ {
		dir := queue[i]
		for _, consumer := range g.tests[dir] {
			testOnly[consumer] = "tests import " + dir
		}
		for _, dependent := range g.reverse[dir] {
			seed(dependent, "imports "+dir)
		}
	}
	for dir, reason := range testOnly {
		seed(dir, reason)
	}
	affected := feature.MatchImpact(bundle, changed, seen)
	if all {
		affected = feature.AnalyzeAffected(bundle, nil, nil, true)
	}
	unit := map[string]bool{}
	for dir := range seen {
		unit[dir] = true
	}
	commands := map[string]bool{}
	race := map[string]bool{}
	for _, af := range affected {
		r.Features = append(r.Features, af.Feature.ID)
		r.Reasons["feature:"+af.Feature.ID] = af.Reason + " " + af.MatchedUnit
		for _, v := range af.Feature.Verifiers {
			if v.Profile != "fast" && v.Profile != "task" {
				continue
			}
			if len(v.Command) == 0 {
				return r, fmt.Errorf("empty feature command for %s", af.Feature.ID)
			}
			// Merge standard feature tests into package batches, preserving -race.
			pkgs, withRace, ok := testPatterns(v.Command)
			if ok && v.Timeout == "" && len(v.Artifacts) == 0 {
				for _, pat := range pkgs {
					found := false
					for dir := range current {
						if matchesTestTarget(pat, dir) {
							found = true
							seed(dir, "feature "+af.Feature.ID)
							if withRace {
								race[dir] = true
							} else {
								unit[dir] = true
							}
						}
					}
					if !found {
						return r, fmt.Errorf("feature %s has unmatched test target %q", af.Feature.ID, pat)
					}
				}
				continue
			}
			key := strings.Join(v.Command, "\x00")
			if !commands[key] {
				commands[key] = true
				r.Commands = append(r.Commands, v.Command)
			}
		}
	}
	for dir := range seen {
		if !current[dir] {
			r.Reasons["package:"+dir] += " (removed, consumers retained)"
			continue
		}
		target := "./" + dir
		if dir == "." {
			target = "."
		}
		r.Packages = append(r.Packages, target)
		if unit[dir] {
			r.Unit = append(r.Unit, target)
		}
		if race[dir] {
			r.Race = append(r.Race, target)
		}
	}
	sort.Strings(r.Packages)
	sort.Strings(r.Unit)
	sort.Strings(r.Race)
	return r, nil
}

func hasPRVerifier(entry compiler.FeatureEntry) bool {
	for _, v := range entry.Verifiers {
		if (v.Profile == "fast" || v.Profile == "task") && len(v.Command) > 0 {
			return true
		}
	}
	return false
}

func testPatterns(args []string) ([]string, bool, bool) {
	var paths []string
	if len(args) < 3 || args[0] != "go" || args[1] != "test" {
		return nil, false, false
	}
	race := false
	for _, arg := range args[2:] {
		switch {
		case arg == "-race":
			race = true
		case arg == "-count=1":
		case arg == "./...":
			paths = append(paths, arg)
		case strings.HasPrefix(arg, "./") || arg == ".":
			paths = append(paths, strings.TrimPrefix(arg, "./"))
		default:
			return nil, false, false
		}
	}
	return paths, race, len(paths) > 0
}

// The architecture graph may omit test-only packages and uses normal build
// tags. Ask Go for the actual universe before dropping a feature wildcard.
// An unavailable or incomplete list disables this optimization.
func testDirectories(ctx context.Context, root string, race bool) []string {
	args := []string{"list", "-json=Dir"}
	if race {
		args = append(args, "-race")
	}
	cmd := exec.CommandContext(ctx, resolveGoBinary(), append(args, "./...")...)
	cmd.Dir = root
	cmd.Env = fsx.EnvWithGoPath(root)
	raw, err := cmd.Output()
	if err != nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var dirs []string
	for {
		var entry struct{ Dir string }
		if err := dec.Decode(&entry); err == io.EOF {
			return dirs
		} else if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, entry.Dir)
		if err != nil || !filepath.IsLocal(rel) {
			return nil
		}
		dirs = append(dirs, filepath.ToSlash(rel))
	}
}

// matchesTestTarget accepts literal Go package directories and subtree patterns.
// Keep directory boundaries intact: ./internal/... never covers ./internalOther.
func matchesTestTarget(target, dir string) bool {
	if target == "./..." {
		return true
	}
	target = strings.TrimPrefix(target, "./")
	base, subtree := strings.CutSuffix(target, "/...")
	return dir == base || (subtree && strings.HasPrefix(dir, base+"/"))
}

// Only fold targets proven covered by a successful batch with the same flags.
// An unrecognized argument, custom timeout or output makes the command atomic.
func withoutCoveredTests(affected []feature.AffectedFeature, dirs []string, tested []string, race bool) []feature.AffectedFeature {
	if len(dirs) == 0 || len(tested) == 0 {
		return affected
	}
	ran := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		for _, target := range tested {
			if matchesTestTarget(target, dir) {
				ran[dir] = true
				break
			}
		}
	}
	isCovered := func(target string) bool {
		found := false
		for _, dir := range dirs {
			if !matchesTestTarget(target, dir) {
				continue
			}
			found = true
			if !ran[dir] {
				return false
			}
		}
		return found
	}
	result := append([]feature.AffectedFeature(nil), affected...)
	for i, af := range affected {
		result[i].Feature.Verifiers = nil
		for _, v := range af.Feature.Verifiers {
			_, withRace, standard := testPatterns(v.Command)
			if standard && race == withRace && v.Timeout == "" && len(v.Artifacts) == 0 && v.Profile == "task" {
				args := append([]string(nil), v.Command[:2]...)
				pending := false
				for _, arg := range v.Command[2:] {
					if !strings.HasPrefix(arg, "-") {
						if isCovered(arg) {
							continue
						}
						pending = true
					}
					args = append(args, arg)
				}
				if !pending {
					continue
				}
				v.Command = args
			}
			result[i].Feature.Verifiers = append(result[i].Feature.Verifiers, v)
		}
	}
	return result
}
