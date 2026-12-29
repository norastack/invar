package compiler

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/pkg/report"
)

type export struct {
	ID   string `yaml:"id"`
	Path string `yaml:"path"`
}

type manifest struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string
	Metadata   struct{ Name string }
	Spec       struct {
		Module        string
		Requires      struct{ Capabilities []string }
		Compatibility struct {
			Versions  []string `yaml:"moduleVersions"`
			Conflicts []string
		}
		Exports struct{ Packs, Conventions []export }
	}
}

type provider struct {
	manifest manifest
	files    map[string][]byte
	packs    map[string]*PatternPack
	cards    map[string]ConventionCard
	fs       *fsx.MemFS
}

var namespace = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

func validRelative(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "\\:\x00\r\n")
}

type readAsset func(string) ([]byte, error)

// loadProvider follows only declared edges, including assets of inactive variants.
// Validate every export before exposing any selected entry.
func loadProvider(d Dependency, read readAsset) (*provider, error) {
	p := &provider{files: map[string][]byte{}, packs: map[string]*PatternPack{}, cards: map[string]ConventionCard{}, fs: fsx.NewMemFS()}
	take := func(name string) ([]byte, error) {
		if !validRelative(name) {
			return nil, fmt.Errorf("invalid export path %q", name)
		}
		if data, ok := p.files[name]; ok {
			return data, nil
		}
		data, err := read(name)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		p.files[name] = data
		return data, p.fs.WriteFile(name, data, 0644)
	}
	data, err := take("manifest.yaml")
	if err != nil {
		return nil, err
	}
	m := &p.manifest
	if err := DecodeStrictYAML("manifest.yaml", data, m); err != nil {
		return nil, err
	}
	if err := validateHeader("manifest.yaml", m.APIVersion, m.Kind, "PackageManifest"); err != nil {
		return nil, err
	}
	if m.Metadata.Name != d.Name || m.Spec.Module != d.Module {
		return nil, fmt.Errorf("manifest.yaml: expected %s module %s, got %s module %s", d.Name, d.Module, m.Metadata.Name, m.Spec.Module)
	}
	if len(m.Spec.Compatibility.Versions) == 0 {
		return nil, fmt.Errorf("manifest.yaml: compatibility.moduleVersions is required")
	}
	for _, capability := range m.Spec.Requires.Capabilities {
		switch capability {
		case "module-selection", "protected-paths", "wiring-patches":
		default:
			return nil, fmt.Errorf("manifest.yaml: unsupported capability %q, upgrade Invar", capability)
		}
	}
	seen := map[string]string{}
	for _, e := range append(slices.Clone(m.Spec.Exports.Packs), m.Spec.Exports.Conventions...) {
		if !strings.HasPrefix(e.ID, d.Name+"/") || !validRelative(e.ID) || !validRelative(e.Path) {
			return nil, fmt.Errorf("manifest.yaml: invalid export %q at %q", e.ID, e.Path)
		}
		if prev, ok := seen[e.ID]; ok {
			return nil, fmt.Errorf("duplicate export %s in %s and %s", e.ID, prev, e.Path)
		}
		seen[e.ID] = e.Path
	}
	for _, e := range m.Spec.Exports.Packs {
		if !strings.HasPrefix(e.Path, "packs/") {
			return nil, fmt.Errorf("%s: expected a packs/ directory", e.Path)
		}
		name := e.Path + "/pack.yaml"
		raw, err := take(name)
		if err != nil {
			return nil, err
		}
		var v PatternPack
		if err := DecodeStrictYAML(name, raw, &v); err != nil {
			return nil, err
		}
		if v.Metadata.Name != e.ID {
			return nil, fmt.Errorf("%s: metadata.name %q differs from export %q", name, v.Metadata.Name, e.ID)
		}
		if len(v.Spec.Verifiers) > 0 {
			return nil, fmt.Errorf("%s: external verifiers forbidden, configure commands in the consumer", name)
		}
		card := v.Metadata.CardFile
		if card == "" {
			card = "card.md"
		}
		if path.Base(card) != card || path.Ext(card) != ".md" {
			return nil, fmt.Errorf("%s: invalid cardFile %q", name, card)
		}
		if _, err := take(e.Path + "/" + card); err != nil {
			return nil, err
		}
		asset := func(file, prefix, suffix string) error {
			if !validRelative(file) || !strings.HasPrefix(file, prefix) || !strings.HasSuffix(file, suffix) {
				return fmt.Errorf("%s: invalid %s asset %q", name, prefix, file)
			}
			_, err := take(e.Path + "/" + file)
			return err
		}
		for _, r := range v.Spec.References {
			if r.File != "" {
				if err := asset(r.File, "references/", ".md"); err != nil {
					return nil, err
				}
			}
		}
		if s := v.Spec.Scaffold; s != nil {
			for _, o := range s.Outputs {
				if err := asset(o.Template, "templates/", ".tmpl"); err != nil {
					return nil, err
				}
			}
			for _, w := range s.WiringPatches {
				if w.Template != "" {
					if err := asset(w.Template, "templates/", ".tmpl"); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	for _, e := range m.Spec.Exports.Conventions {
		if !strings.HasPrefix(e.Path, "conventions/") || !isYAMLFile(e.Path) {
			return nil, fmt.Errorf("%s: expected conventions/ YAML", e.Path)
		}
		raw, err := take(e.Path)
		if err != nil {
			return nil, err
		}
		var c ConventionCard
		if err := DecodeStrictYAML(e.Path, raw, &c); err != nil {
			return nil, err
		}
		if c.Metadata.Name != e.ID {
			return nil, fmt.Errorf("%s: metadata.name %q differs from export %q", e.Path, c.Metadata.Name, e.ID)
		}
		for _, pb := range c.Spec.Playbooks {
			if pb.File == "" {
				continue
			}
			if !validRelative(pb.File) || !strings.HasPrefix(pb.File, "playbooks/") || path.Ext(pb.File) != ".md" {
				return nil, fmt.Errorf("%s: invalid playbook %q", e.Path, pb.File)
			}
			if _, err := take(path.Dir(e.Path) + "/" + pb.File); err != nil {
				return nil, err
			}
		}
	}
	p.packs, err = LoadPacksFromFS(p.fs, "packs")
	if err != nil {
		return nil, err
	}
	cards, err := LoadCardsFromFS(p.fs, "conventions", "dependency")
	if err != nil {
		return nil, err
	}
	for _, c := range cards {
		p.cards[c.Metadata.Name] = c
	}
	for _, id := range d.Packs {
		if p.packs[id] == nil {
			return nil, fmt.Errorf("pack %q not exported", id)
		}
	}
	for _, id := range d.Conventions {
		if _, ok := p.cards[id]; !ok {
			return nil, fmt.Errorf("convention %q not exported", id)
		}
	}
	return p, nil
}

func (p *provider) fingerprints() (string, map[string]string) {
	hashes := map[string]string{}
	h := sha256.New()
	for _, file := range slices.Sorted(maps.Keys(p.files)) {
		hashes[file] = report.HashBytes(p.files[file])
		fmt.Fprintf(h, "%d:%s:%s\n", len(file), file, hashes[file])
	}
	return fmt.Sprintf("%x", h.Sum(nil)), hashes
}
