package golang

import (
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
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
func ModuleInput(root string, raw []byte, module string, conflicts []string, local bool) (string, string, error) {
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
	work := "off"
	if root != "" {
		work = os.Getenv("GOWORK")
	}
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
		rootInfo, err := os.Stat(root)
		if err != nil {
			return "", "", err
		}
		member := false
		source := ""
		for _, u := range wf.Use {
			dir := resolveDir(filepath.Dir(work), u.Path)
			info, err := os.Stat(dir)
			if err != nil {
				return "", "", err
			}
			member = member || os.SameFile(rootInfo, info)
			b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
			if err != nil {
				return "", "", err
			}
			path := modfile.ModulePath(b)
			if slices.Contains(conflicts, path) {
				return "", "", fmt.Errorf("conflicting module %s in go.work", path)
			}
			if path == module {
				if source != "" {
					return "", "", fmt.Errorf("duplicate go.work use for %s", module)
				}
				source = dir
			}
		}
		if !member {
			return "", "", fmt.Errorf("%s: target module %s is not in go.work use", work, root)
		}
		if source != "" {
			for _, r := range wf.Replace {
				if r.Old.Path == module && r.Old.Version == "" {
					return "", "", fmt.Errorf("go.work both uses and replaces %s", module)
				}
			}
			return useLocal(source)
		}
		if version == "" {
			return "", "", fmt.Errorf("missing %s in go.mod or go.work", module)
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
	if version == "" && local {
		return "", "", fmt.Errorf("missing %s in go.mod or go.work", module)
	}
	for _, r := range mf.Replace {
		if r.Old.Path == module && (r.Old.Version == "" || r.Old.Version == version) {
			if !local || r.New.Version != "" {
				return "", "", fmt.Errorf("unverified go.mod replacement for %s", module)
			}
			return useLocal(resolveDir(root, r.New.Path))
		}
	}
	return version, "", nil
}

func resolveDir(root, dir string) string {
	if filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(root, dir)
}

// ModulePath parses quoted module paths, tabs and trailing comments.
func ModulePath(data []byte) string { return modfile.ModulePath(data) }

// CheckPackageName verifies the actual normalized package identifier.
func CheckPackageName(name string) error {
	if !token.IsIdentifier(name) || name == "main" || name == "_" {
		return fmt.Errorf("%q is not an importable Go package name", name)
	}
	return nil
}

func CheckImportPath(name string) error { return module.CheckImportPath(name) }
