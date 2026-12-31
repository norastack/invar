package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// CodeMapInputs includes tracked files and new, non-ignored files. Never
// silently fall back to publishing ignored sources if Git metadata is broken.
func CodeMapInputs(ctx context.Context, root string) (map[string]bool, error) {
	for dir := root; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if filepath.Dir(dir) == dir {
			return nil, nil
		}
	}
	out, err := runGit(ctx, root, "ls-files", "--cached", "--others", "--exclude-standard", "-z", "--", ".")
	if err != nil {
		return nil, err
	}
	files := map[string]bool{}
	for _, name := range strings.Split(out, "\x00") {
		files[name] = true
	}
	return files, nil
}

// Map metadata isn't executable policy. Keep unknown files in .invar/ protected.
func IsCodeMapData(name string) bool {
	switch name {
	case ".invar/codemap/index.json", ".invar/codemap/symbols.json", ".invar/codemap/dependencies.json",
		".invar/codemap/calls.json", ".invar/codemap/references.json", ".invar/codemap/implementations.json":
		return true
	}
	return false
}
