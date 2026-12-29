package golang

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/mod/modfile"
)

// SelectModule resolves one optional dependency from declared requirements.
// No network, workspace traversal or module edits. An empty version set is preview-only.
func SelectModule(data []byte, choices map[string][]string, choice string, preview bool) (string, string, error) {
	if choice == "generic" {
		return "", "", nil
	}
	mf, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return "", "", fmt.Errorf("parse go.mod: %w", err)
	}
	var selected, version string
	for _, req := range mf.Require {
		name := req.Mod.Path
		if _, ok := choices[name]; !ok {
			continue
		}
		if selected != "" {
			return "", "", fmt.Errorf("conflicting requirements %s and %s in go.mod: keep one path or choose generic", selected, name)
		}
		selected, version = name, req.Mod.Version
	}
	if choice != "auto" && choice != selected {
		return "", "", fmt.Errorf("%q does not match go.mod: require the selected module or choose generic", choice)
	}
	if selected == "" {
		return "", "", nil
	}
	for _, rep := range mf.Replace {
		if rep.Old.Path == selected && (rep.Old.Version == "" || rep.Old.Version == version) {
			return "", "", fmt.Errorf("go.mod replaces %s: remove the unverified replacement or choose generic", selected)
		}
	}
	versions := choices[selected]
	if len(versions) == 0 {
		if !preview {
			return "", "", fmt.Errorf("%s@%s is preview-only: use --dry-run or choose generic", selected, version)
		}
		return selected, "Unverified preview only: " + selected + "@" + version, nil
	}
	if !slices.Contains(versions, version) {
		return "", "", fmt.Errorf("unverified %s@%s in go.mod: choose %v or generic", selected, version, versions)
	}
	return selected, "Verify the final build list against " + selected + "@" + version, nil
}

// ModuleInput inspects declared module paths without invoking Go during editing.
// A go.work use or a local replace must be explicitly paired with a workspace.
func ModuleInput(root, module string, conflicts []string, local bool) (string, string, error) {
	raw, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", "", fmt.Errorf("select module with -C at its go.mod: %w", err)
	}
	mf, err := modfile.Parse("go.mod", raw, nil)
	if err != nil {
		return "", "", err
	}
	version := ""
	for _, r := range mf.Require {
		if slices.Contains(conflicts, r.Mod.Path) {
			return "", "", fmt.Errorf("conflicting module paths %s and %s in go.mod", module, r.Mod.Path)
		}
		if r.Mod.Path == module {
			version = r.Mod.Version
		}
	}
	useLocal := func(dir string) (string, string, error) {
		b, e := os.ReadFile(filepath.Join(dir, "go.mod"))
		if e != nil {
			return "", "", e
		}
		if modfile.ModulePath(b) != module {
			return "", "", fmt.Errorf("%s: local module does not match %s", dir, module)
		}
		return "local", dir, nil
	}
	work := os.Getenv("GOWORK")
	if work == "" || work == "auto" {
		work = ""
		for dir := root; ; dir = filepath.Dir(dir) {
			f := filepath.Join(dir, "go.work")
			if _, err := os.Stat(f); err == nil {
				work = f
				break
			} else if !os.IsNotExist(err) {
				return "", "", err
			}
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	if work != "" && work != "off" {
		if !local {
			return "", "", fmt.Errorf("active Go workspace %s: use GOWORK=off for locked dependencies", work)
		}
		data, err := os.ReadFile(work)
		if err != nil {
			return "", "", err
		}
		wf, err := modfile.ParseWork(work, data, nil)
		if err != nil {
			return "", "", err
		}
		for _, u := range wf.Use {
			dir := resolveDir(filepath.Dir(work), u.Path)
			b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
			if err != nil {
				return "", "", err
			}
			if modfile.ModulePath(b) == module {
				return useLocal(dir)
			}
		}
		for _, r := range wf.Replace {
			if r.Old.Path == module && (r.Old.Version == "" || r.Old.Version == version) {
				if r.New.Version != "" {
					return "", "", fmt.Errorf("unverified go.work version replacement for %s", module)
				}
				return useLocal(resolveDir(filepath.Dir(work), r.New.Path))
			}
		}
	}
	for _, r := range mf.Replace {
		if r.Old.Path == module && (r.Old.Version == "" || r.Old.Version == version) {
			if !local || r.New.Version != "" {
				return "", "", fmt.Errorf("unverified go.mod replacement for %s", module)
			}
			return useLocal(resolveDir(root, r.New.Path))
		}
	}
	if version == "" && local {
		return "", "", fmt.Errorf("missing %s in go.mod or go.work", module)
	}
	return version, "", nil
}

func resolveDir(root, dir string) string {
	if filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(root, dir)
}
