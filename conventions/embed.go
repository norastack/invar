// Package conventions embeds curated, vendor-neutral coding ConventionCards and Playbooks into invar.
package conventions

import (
	"embed"
	"io/fs"
	"path/filepath"

	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/fsx"
)

//go:embed all:go all:common all:k8s
var embeddedFS embed.FS

// BuiltinFS returns an in-memory FS populated with all embedded ConventionCards and Playbook files.
func BuiltinFS() (*fsx.MemFS, error) {
	mem := fsx.NewMemFS()
	err := fs.WalkDir(embeddedFS, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		data, err := embeddedFS.ReadFile(p)
		if err != nil {
			return err
		}
		return mem.WriteFile(filepath.ToSlash(p), data, 0o644)
	})
	if err != nil {
		return nil, err
	}
	return mem, nil
}

// LoadBuiltin loads and strictly validates all embedded ConventionCards and companion Playbook files.
func LoadBuiltin() ([]compiler.ConventionCard, error) {
	mem, err := BuiltinFS()
	if err != nil {
		return nil, err
	}
	return compiler.LoadCardsFromFS(mem, "", "builtin")
}
