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
	inputs        map[string]string
}

func NewPlan(dir string, force, dry bool) (*Plan, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root := workspace.Root(abs)
	disk, err := fsx.NewOsFS(root)
	if err != nil {
		return nil, err
	}
	_, catalog, err := ResolveCatalog(root)
	if err != nil {
		return nil, err
	}
	return &Plan{
		catalog: catalog, disk: disk, FS: fsx.NewOverlayFS(disk),
		Force: force, DryRun: dry,
		owners: map[string]string{}, inputs: map[string]string{},
	}, nil
}

func (p *Plan) claim(file, anchor, owner string, external bool) error {
	if !fs.ValidPath(file) || file == "." || strings.ContainsAny(file, "\\:\x00") || strings.Contains(file, "${") {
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
