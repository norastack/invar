package compiler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/workspace"
	"github.com/norastack/invar/pkg/report"
)

const (
	DeclarationFile = ".invar/dependencies.yaml"
	LockFile        = ".invar/dependencies.lock"
)

type Dependency struct {
	Name, Source, Module, Path, Version string
	Packs, Conventions                  []string `yaml:",omitempty"`
}
type LockedDependency struct {
	Dependency    `yaml:",inline"`
	Revision      string
	ModuleVersion string `yaml:"moduleVersion"`
	ModuleDigest  string `yaml:"moduleDigest"`
	Digest        string
	Capabilities  []string `yaml:"capabilities,omitempty"`
	Files         map[string]string
	LocalSource   string `yaml:"localSource,omitempty"`
	LocalModule   string `yaml:"localModule,omitempty"`
}

type DependencyLock struct {
	APIVersion   string `yaml:"apiVersion"`
	Kind         string
	Dependencies []LockedDependency
}

type ModuleInput func(root string, raw []byte, module string, conflicts []string, local bool) (version, dir string, err error)

type Resolution struct {
	Root      string
	Contracts fsx.FS
	Inspect   ModuleInput
	Trusted   bool
	Isolated  bool
	// Prepare permits network access only during deps sync/update.
	Prepare, Locked bool
	Update          string
}

type resolved struct {
	entries   []LockedDependency
	providers map[string]*provider
}

func readDocument(src fsx.FS, name string, out any) error {
	b, err := src.ReadFile(name)
	if err != nil {
		return err
	}
	return DecodeStrictYAML(name, b, out)
}

func readRequests(src fsx.FS) ([]Dependency, error) {
	var doc struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string
		Spec       struct{ Dependencies []Dependency }
	}
	if err := readDocument(src, DeclarationFile, &doc); err != nil {
		return nil, err
	}
	if err := validateHeader(DeclarationFile, doc.APIVersion, doc.Kind, "Dependencies"); err != nil {
		return nil, err
	}
	requests := doc.Spec.Dependencies
	seen := map[string]bool{}
	for i := range requests {
		d := &requests[i]
		if d.Path == "" {
			d.Path = "invar"
		}
		if !namespace.MatchString(d.Name) || seen[d.Name] || !validRelative(d.Path) ||
			!validRelative(d.Module) || strings.HasPrefix(d.Module, "-") || strings.ContainsAny(d.Module, "@ ") ||
			d.Source == "" || strings.ContainsAny(d.Source, "@?#\n\r") || d.Version == "" || len(d.Packs)+len(d.Conventions) == 0 {
			return nil, fmt.Errorf("%s: invalid or duplicate dependency %q at index %d (check source, module, path, version and selection)", DeclarationFile, d.Name, i)
		}
		if len(d.Packs) == 0 {
			d.Packs = nil
		}
		if len(d.Conventions) == 0 {
			d.Conventions = nil
		}
		seen[d.Name] = true
		ids := map[string]bool{}
		for _, group := range [][]string{d.Packs, d.Conventions} {
			slices.Sort(group)
			for _, id := range group {
				if ids[id] || !strings.HasPrefix(id, d.Name+"/") {
					return nil, fmt.Errorf("%s: duplicate or invalid selection %q", d.Name, id)
				}
				ids[id] = true
			}
		}
	}
	slices.SortFunc(requests, func(a, b Dependency) int { return strings.Compare(a.Name, b.Name) })
	return requests, nil
}

func (r Resolution) replacements(requests []Dependency) (map[string]string, error) {
	if r.Isolated && r.Trusted {
		return nil, nil
	}
	file := os.Getenv("INVAR_WORK")
	if file == "" || file == "off" {
		return nil, nil
	}
	if r.Trusted || r.Prepare {
		return nil, fmt.Errorf("INVAR_WORK is local only: unset it for preparation or trusted verification")
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(r.Root, file)
	}
	var doc struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string
		Spec       struct{ Replace map[string]string }
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if err := DecodeStrictYAML(file, b, &doc); err != nil {
		return nil, err
	}
	if err := validateHeader(file, doc.APIVersion, doc.Kind, "Workspace"); err != nil {
		return nil, err
	}
	for name, dir := range doc.Spec.Replace {
		if !slices.ContainsFunc(requests, func(d Dependency) bool { return d.Name == name }) || dir == "" {
			return nil, fmt.Errorf("%s: undeclared or empty replacement %q", file, name)
		}
		if !filepath.IsAbs(dir) {
			doc.Spec.Replace[name] = filepath.Join(filepath.Dir(file), dir)
		}
	}
	return doc.Spec.Replace, nil
}

func (r Resolution) resolve(ctx context.Context) (*resolved, error) {
	requests, err := readRequests(r.Contracts)
	if err != nil {
		return nil, err
	}
	local, err := r.replacements(requests)
	if err != nil {
		return nil, err
	}
	hasLock, err := r.Contracts.Exists(LockFile)
	if err != nil {
		return nil, err
	}
	if !hasLock && (r.Locked || r.Update != "") {
		return nil, fmt.Errorf("%s missing: run invar deps sync", LockFile)
	}
	old := map[string]LockedDependency{}
	if hasLock {
		var lock DependencyLock
		if err := readDocument(r.Contracts, LockFile, &lock); err != nil {
			return nil, err
		}
		if err := validateHeader(LockFile, lock.APIVersion, lock.Kind, "DependencyLock"); err != nil {
			return nil, err
		}
		for _, l := range lock.Dependencies {
			if _, ok := old[l.Name]; ok || l.LocalSource != "" || l.LocalModule != "" || !validRevision(l) || l.ModuleVersion == "" || l.ModuleVersion == "local" || !digestFormat.MatchString(l.Digest) {
				return nil, fmt.Errorf("%s: invalid entry %s", LockFile, l.Name)
			}
			old[l.Name] = l
		}
	}
	if r.Update != "" && !slices.ContainsFunc(requests, func(d Dependency) bool { return d.Name == r.Update }) {
		return nil, fmt.Errorf("unknown dependency %q", r.Update)
	}
	result := &resolved{providers: map[string]*provider{}}
	for _, d := range requests {
		prior, exists := old[d.Name]
		delete(old, d.Name)
		fresh := r.Prepare && (!hasLock || r.Update == d.Name)
		if !fresh && local[d.Name] == "" && (!exists || !reflect.DeepEqual(d, prior.Dependency)) {
			return nil, fmt.Errorf("%s: missing or stale %s, run deps sync for a new lock or deps update %s", d.Name, LockFile, d.Name)
		}
		l, p, err := r.load(ctx, d, prior, fresh, local[d.Name])
		if err != nil {
			return nil, fmt.Errorf("dependency %s (%s): %w", d.Name, d.Source, err)
		}
		result.entries = append(result.entries, l)
		result.providers[d.Name] = p
	}
	if len(old) > 0 {
		return nil, fmt.Errorf("%s: undeclared sources %v, review removals and regenerate lock", LockFile, slices.Sorted(maps.Keys(old)))
	}
	return result, nil
}

var digestFormat = regexp.MustCompile("^[0-9a-f]{64}$")

var gitRevision = regexp.MustCompile("^[0-9a-f]{40}$")

func validRevision(l LockedDependency) bool {
	if l.Source == l.Module {
		data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(l.Revision, "h1:"))
		return strings.HasPrefix(l.Revision, "h1:") && err == nil && len(data) == 32 && (l.Version == "auto" || l.Version == l.ModuleVersion)
	}
	if gitRevision.MatchString(l.Version) && l.Version != l.Revision {
		return false
	}
	return gitRevision.MatchString(l.Revision)
}

func (r Resolution) load(ctx context.Context, d Dependency, prior LockedDependency, fresh bool, local string) (LockedDependency, *provider, error) {
	l := LockedDependency{Dependency: d, Revision: prior.Revision, ModuleVersion: prior.ModuleVersion, LocalSource: local}
	var raw []byte
	var err error
	if r.Root == "" && r.Trusted && !r.Prepare {
		raw, err = r.Contracts.ReadFile("go.mod")
	} else {
		raw, err = os.ReadFile(filepath.Join(r.Root, "go.mod"))
	}
	if err != nil {
		return l, nil, fmt.Errorf("select target module with -C: %w", err)
	}
	l.ModuleDigest = report.HashBytes(raw)
	if local == "" && !fresh && l.ModuleDigest != prior.ModuleDigest && r.Update == "" {
		return l, nil, fmt.Errorf("go.mod changed: review selected versions with deps update %s", d.Name)
	}
	if r.Inspect == nil {
		return l, nil, fmt.Errorf("module inspection unavailable")
	}
	declared, dir, err := r.Inspect(r.Root, raw, d.Module, nil, local != "")
	if err != nil {
		return l, nil, err
	}
	var p *provider
	switch {
	case local != "":
		l.ModuleVersion, l.LocalModule, l.Revision = declared, dir, "workspace"
		p, err = directoryProvider(d, local, "")
	default:
		moduleSource := d.Source == d.Module
		if r.Prepare {
			mod, e := workspace.ResolveModule(ctx, r.Root, d.Module, moduleSource)
			if e != nil {
				return l, nil, e
			}
			if !fresh && r.Update != "" {
				prior.ModuleDigest = l.ModuleDigest
			}
			if !fresh && mod.Version != prior.ModuleVersion {
				return l, nil, fmt.Errorf("selected %s differs from locked %s", mod.Version, prior.ModuleVersion)
			}
			l.ModuleVersion = mod.Version
			if moduleSource {
				if d.Version != "auto" && d.Version != mod.Version {
					return l, nil, fmt.Errorf("use a separate Git source for a different specification revision")
				}
				l.Revision = mod.Sum
				p, err = directoryProvider(d, mod.Dir, d.Path)
			}
		}
		if !fresh && p == nil && err == nil {
			p, err = cachedProvider(d, prior.Digest)
			if err != nil && (!r.Prepare || !os.IsNotExist(err)) {
				return l, nil, fmt.Errorf("cache %s: %w, prepare with deps sync --locked", prior.Digest, err)
			}
		}
		if p == nil && r.Prepare && !moduleSource {
			ref := prior.Revision
			if fresh {
				ref = d.Version
				if ref == "auto" {
					ref = l.ModuleVersion
				}
			}
			rev, e := workspace.GitAssets(ctx, r.Root, d.Source, ref, d.Path, func(read func(string) ([]byte, error)) error {
				var loadErr error
				p, loadErr = loadProvider(d, read)
				return loadErr
			})
			if e != nil {
				return l, nil, e
			}
			l.Revision = rev
			err = nil
		}
	}
	if err != nil {
		return l, nil, err
	}
	if p == nil {
		return l, nil, fmt.Errorf("missing provider, run deps sync --locked")
	}
	compat := p.manifest.Spec.Compatibility
	if !slices.Contains(compat.Versions, l.ModuleVersion) {
		return l, nil, fmt.Errorf("unverified %s@%s, manifest supports %v", d.Module, l.ModuleVersion, compat.Versions)
	}
	if len(compat.Conflicts) > 0 {
		if _, _, err := r.Inspect(r.Root, raw, d.Module, compat.Conflicts, local != ""); err != nil {
			return l, nil, err
		}
	}
	l.Digest, l.Files = p.fingerprints()
	if len(p.manifest.Spec.Requires.Capabilities) > 0 {
		l.Capabilities = p.manifest.Spec.Requires.Capabilities
	}
	if !fresh && local == "" && !reflect.DeepEqual(l, prior) {
		return l, nil, fmt.Errorf("%s differs from resolved revision, module or file digests", LockFile)
	}
	if r.Prepare && !validRevision(l) {
		return l, nil, fmt.Errorf("source did not resolve to an immutable revision")
	}
	if r.Prepare {
		if err := storeProvider(l.Digest, p); err != nil {
			return l, nil, err
		}
	}
	return l, p, nil
}

func directoryProvider(d Dependency, dir, prefix string) (*provider, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return loadProvider(d, func(name string) ([]byte, error) {
		if prefix != "" {
			name = prefix + "/" + name
		}
		for part := name; part != "."; part = filepath.Dir(part) {
			fi, err := root.Lstat(part)
			if err != nil {
				return nil, err
			}
			if fi.Mode()&fs.ModeSymlink != 0 || part == name && !fi.Mode().IsRegular() {
				return nil, fmt.Errorf("symlink or special file forbidden: %s", part)
			}
		}
		return root.ReadFile(name)
	})
}

func cacheFile(digest string) (string, error) {
	dir := os.Getenv("INVAR_CACHE")
	if dir == "" {
		home, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, "invar")
	}
	if !filepath.IsAbs(dir) || !digestFormat.MatchString(digest) {
		return "", fmt.Errorf("invalid digest or non-absolute INVAR_CACHE")
	}
	return filepath.Join(dir, "providers", digest+".json"), nil
}

func cachedProvider(d Dependency, digest string) (*provider, error) {
	file, err := cacheFile(digest)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var files map[string][]byte
	if err := json.Unmarshal(data, &files); err != nil {
		return nil, err
	}
	p, err := loadProvider(d, func(name string) ([]byte, error) {
		value, ok := files[name]
		if !ok {
			return nil, fmt.Errorf("missing cached asset %s", name)
		}
		return value, nil
	})
	if err != nil {
		return nil, err
	}
	if got, _ := p.fingerprints(); got != digest || len(p.files) != len(files) {
		return nil, fmt.Errorf("content digest mismatch for %s", d.Name)
	}
	return p, nil
}

func storeProvider(digest string, p *provider) error {
	file, err := cacheFile(digest)
	if err != nil {
		return err
	}
	data, err := json.Marshal(p.files)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	return atomicWrite(file, data, 0444)
}

func atomicWrite(file string, data []byte, mode fs.FileMode) error {
	if old, err := os.ReadFile(file); err == nil && bytes.Equal(old, data) {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".invar-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// Dependencies lists or prepares a complete validated set before replacing a lock.
func (r Resolution) Dependencies(ctx context.Context, opts CompileOptions) (DependencyLock, error) {
	catalog, err := r.Catalog(ctx, opts)
	if err != nil {
		return DependencyLock{}, err
	}
	if !catalog.Explicit {
		return DependencyLock{}, fmt.Errorf("no %s: declare provider inputs before preparing dependencies", DeclarationFile)
	}
	lock := DependencyLock{APIVersion: ExpectedAPIVersion, Kind: "DependencyLock", Dependencies: catalog.Dependencies}
	if r.Prepare && !r.Locked && !r.Trusted {
		disk, err := fsx.NewOsFS(r.Root)
		if err != nil {
			return DependencyLock{}, err
		}
		exists, err := r.Contracts.Exists(LockFile)
		if err != nil {
			return DependencyLock{}, err
		}
		if !exists || r.Update != "" {
			data, err := yaml.Marshal(lock)
			if err != nil {
				return DependencyLock{}, err
			}
			if err := disk.ReplaceFile(LockFile, data, 0644); err != nil {
				return DependencyLock{}, err
			}
		}
	}
	return lock, nil
}
