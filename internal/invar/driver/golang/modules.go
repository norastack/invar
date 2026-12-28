package golang

import (
	"fmt"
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
