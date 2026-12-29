package pack

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/norastack/invar/internal/invar/fsx"
	"github.com/norastack/invar/internal/invar/workspace"
	"github.com/norastack/invar/pkg/report"
)

// Plan owns a single catalog, input snapshot and overlay for one request.
type Plan struct {
	catalog       map[string]Entry
	disk          *fsx.OsFS
	FS            *fsx.OverlayFS
	Force, DryRun bool
	owners        map[string]string
	proposals     map[string]string
	inputs        map[string]string
}

func NewPlan(dir string, force, dry bool) (*Plan, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("expected a workspace directory: %s", dir)
	}
	root := workspace.Root(abs)
	_, catalog, err := ResolveCatalog(root)
	if err != nil {
		return nil, err
	}
	return newPlan(root, catalog, force, dry)
}

func newPlan(root string, catalog map[string]Entry, force, dry bool) (*Plan, error) {
	disk, err := fsx.NewOsFS(root)
	if err != nil {
		return nil, err
	}
	return &Plan{
		catalog:   catalog,
		disk:      disk,
		FS:        fsx.NewOverlayFS(disk),
		Force:     force,
		DryRun:    dry,
		owners:    map[string]string{},
		inputs:    map[string]string{},
		proposals: map[string]string{},
	}, nil
}

func (p *Plan) claim(file, anchor, owner string, external bool) error {
	if !fs.ValidPath(file) || file == "." || strings.ContainsAny(file, "\\:\x00\r\n") || strings.Contains(file, "${") {
		return fmt.Errorf("%s: invalid target %q", owner, file)
	}
	if external {
		for _, part := range strings.Split(file, "/") {
			if strings.HasPrefix(part, ".") || part == "go.mod" || part == "go.sum" || part == "go.work" || part == "invar.work" {
				return fmt.Errorf("%s: protected consumer path %s", owner, file)
			}
		}
	}
	if owner != "" {
		key := file
		if anchor != "" {
			key += ":" + anchor
		}
		if prev, ok := p.owners[key]; ok && prev != owner {
			return fmt.Errorf("%s claimed by both %s and %s", key, prev, owner)
		}
		p.owners[key] = owner
	}
	if _, ok := p.inputs[file]; !ok {
		digest, err := p.snapshot(file)
		if err != nil {
			return err
		}
		p.inputs[file] = digest
	}
	return nil
}

// propose reserves a complete file. Multiple instances may share identical
// plumbing, but must not silently discard different versions of it.
func (p *Plan) propose(file, owner string, data []byte, external bool) error {
	if err := p.claim(file, "", owner, external); err != nil {
		return err
	}
	digest := report.HashBytes(data)
	if prev, ok := p.proposals[file]; ok && prev != digest {
		return fmt.Errorf("%s: conflicting outputs for %s, choose separate targets", owner, file)
	}
	for other := range p.proposals {
		if strings.HasPrefix(other, file+"/") || strings.HasPrefix(file, other+"/") {
			return fmt.Errorf("incompatible file and directory targets %q and %q", file, other)
		}
	}
	p.proposals[file] = digest
	return nil
}

// WriteBlueprint stages service plumbing under the same checks as pack outputs.
func (p *Plan) WriteBlueprint(file string, data []byte, keepExisting bool) (fsx.OpKind, error) {
	if err := p.propose(file, "Blueprint", data, false); err != nil {
		return "", err
	}
	return fsx.NewFileManager(p.FS, !keepExisting, false).WriteManaged(file, data, keepExisting)
}

func (p *Plan) snapshot(file string) (string, error) {
	target := p.disk.Root()
	for _, part := range strings.Split(file, "/") {
		target = filepath.Join(target, part)
		info, err := os.Lstat(target)
		if os.IsNotExist(err) {
			return "absent", nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.Mode().IsRegular() && !info.IsDir()) {
			return "", fmt.Errorf("unsafe target %s in %s", target, file)
		}
	}
	raw, err := p.disk.ReadFile(file)
	if err != nil {
		return "", err
	}
	return report.HashBytes(raw), nil
}

func (p *Plan) digest(result *report.ScaffoldResult) (string, error) {
	data, err := json.Marshal([]any{p.inputs, result})
	if err != nil {
		return "", err
	}
	return report.HashBytes(data), nil
}

func (p *Plan) Flush() error {
	if p.DryRun {
		return nil
	}
	for file, before := range p.inputs {
		now, err := p.snapshot(file)
		if err != nil {
			return err
		}
		if now != before {
			return fmt.Errorf("%s changed during planning, review a fresh preview", file)
		}
	}
	return p.FS.Flush()
}
