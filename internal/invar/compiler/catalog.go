package compiler

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/pkg/report"
)

// Catalog is request-local. Each pack carries the filesystem it was parsed from.
type Catalog struct {
	Policies     []PolicyBundle
	Packs        map[string]*PatternPack
	Sources      map[string]fsx.FS
	Cards        []ConventionCard
	Dependencies []LockedDependency
	Explicit     bool
}

func (l LockedDependency) Origin() string {
	src := l.Source
	if l.LocalSource != "" {
		src = l.LocalSource
	}
	return fmt.Sprintf("%s@%s (%s@%s, sha256:%s)", src, l.Revision, l.Module, l.ModuleVersion, l.Digest)
}

func (c *Catalog) add(name string, p *PatternPack, src fsx.FS, tier, origin string) error {
	if prev := c.Packs[name]; c.Explicit && prev != nil {
		return fmt.Errorf("pack %q conflicts between %s and %s: use separate IDs", name, prev.Origin, origin)
	}
	copy := *p
	copy.Tier = tier
	copy.Origin = origin
	c.Packs[name] = &copy
	c.Sources[name] = src
	return nil
}

func (c *Catalog) card(v ConventionCard, tier string) error {
	v.Tier = tier
	v.Builtin = tier == "builtin"
	replace := -1
	for i, prev := range c.Cards {
		// CLI and MCP use EqualFold. Resolve precedence only on exact
		// cross-tier names, never on ambiguous names or directory order.
		if !strings.EqualFold(prev.Metadata.Name, v.Metadata.Name) {
			continue
		}
		exact := prev.Metadata.Name == v.Metadata.Name
		if (!exact || prev.Tier == tier) && (prev.hasAssets() || v.hasAssets()) {
			return fmt.Errorf("convention %q (%s:%s) conflicts with %q (%s:%s)",
				v.Metadata.Name, tier, v.sourceFile, prev.Metadata.Name, prev.Tier, prev.sourceFile)
		}
		if exact {
			if c.Explicit {
				return fmt.Errorf("convention %q conflicts between %s and %s", v.Metadata.Name, prev.Tier, tier)
			}
			replace = i
		}
	}
	if replace >= 0 {
		c.Cards[replace] = v
	} else {
		c.Cards = append(c.Cards, v)
	}
	return nil
}

func (c *Catalog) layer(src fsx.FS, base, tier string) error {
	packs, err := LoadPacksFromFS(src, base+"packs")
	if err != nil {
		return err
	}
	for name, p := range packs {
		if err := c.add(name, p, src, tier, tier+":"+p.SourceDir); err != nil {
			return err
		}
	}
	cards, err := LoadCardsFromFS(src, base+"conventions", tier)
	if err != nil {
		return err
	}
	for _, v := range cards {
		if err := c.card(v, tier); err != nil {
			return err
		}
	}
	return nil
}

func (r Resolution) Catalog(ctx context.Context, opts CompileOptions) (*Catalog, error) {
	explicit, err := r.Contracts.Exists(DeclarationFile)
	if err != nil {
		return nil, err
	}
	c := &Catalog{Packs: map[string]*PatternPack{}, Sources: map[string]fsx.FS{}, Explicit: explicit}
	if explicit && opts.Generic != nil {
		opts.BuiltinPacks, opts.BuiltinCards = opts.Generic(opts.BuiltinPacks, opts.BuiltinCards)
	}
	for name, p := range opts.BuiltinPacks {
		if err := c.add(name, p, opts.BuiltinFS, "builtin", "builtin:"+name); err != nil {
			return nil, err
		}
	}
	for _, card := range opts.BuiltinCards {
		if err := c.card(card, "builtin"); err != nil {
			return nil, err
		}
	}
	if explicit {
		resolved, err := r.resolve(ctx)
		if err != nil {
			return nil, err
		}
		c.Dependencies = resolved.entries
		for _, l := range c.Dependencies {
			p := resolved.providers[l.Name]
			tier := "dependency"
			if l.LocalSource != "" {
				tier = "workspace"
			}
			for _, id := range l.Packs {
				if err := c.add(id, p.packs[id], p.fs, tier, l.Origin()); err != nil {
					return nil, err
				}
			}
			for _, id := range l.Conventions {
				if err := c.card(p.cards[id], tier+":"+l.Origin()); err != nil {
					return nil, err
				}
			}
		}
	} else {
		if file := os.Getenv("INVAR_WORK"); !r.Isolated && file != "" && file != "off" {
			return nil, fmt.Errorf("%s required for INVAR_WORK", DeclarationFile)
		}
		if exists, err := r.Contracts.Exists(LockFile); err != nil {
			return nil, err
		} else if exists {
			return nil, fmt.Errorf("%s exists without %s", LockFile, DeclarationFile)
		}
		if !r.Trusted && !r.Isolated {
			for name, p := range opts.GlobalPacks {
				if err := c.add(name, p, nil, "global", "global:"+name); err != nil {
					return nil, err
				}
			}
			for _, v := range opts.GlobalCards {
				if err := c.card(v, "global"); err != nil {
					return nil, err
				}
			}
			if home := fsx.GlobalHomeDir(); r.Root != "" && home != "" && filepath.Clean(home) != r.Root {
				global, err := fsx.NewOsFS(home)
				if err != nil {
					return nil, err
				}
				if err := c.layer(global, "", "global"); err != nil {
					return nil, fmt.Errorf("global catalog %s: %w", home, err)
				}
			}
		}
	}
	if err := c.layer(r.Contracts, ".invar/", "repo"); err != nil {
		return nil, err
	}
	return c, nil
}

func (b *CompiledBundle) DependencyDigest() string {
	if len(b.Dependencies) == 0 {
		return ""
	}
	data, _ := json.Marshal(b.Dependencies)
	return report.HashBytes(data)
}

func (l LockedDependency) Changes(old LockedDependency) []string {
	var changes []string
	for file, hash := range l.Files {
		if old.Files[file] != hash {
			changes = append(changes, file)
		}
	}
	for file := range old.Files {
		if _, ok := l.Files[file]; !ok {
			changes = append(changes, file)
		}
	}
	slices.Sort(changes)
	return changes
}
