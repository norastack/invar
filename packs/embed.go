// Package packs embeds official built-in PatternPacks into the invar binary.
package packs

import (
	"embed"
	"io/fs"
	"path/filepath"

	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/fsx"
)

//go:embed all:go all:hexagonal all:k8s all:service all:worker all:event all:cli all:mcp
var embeddedFS embed.FS

// BuiltinFS returns an in-memory FS populated with all embedded PatternPack files.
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

// LoadBuiltin returns all compiled built-in PatternPacks keyed by metadata.name.
func LoadBuiltin() (map[string]*compiler.PatternPack, *fsx.MemFS, error) {
	mem, err := BuiltinFS()
	if err != nil {
		return nil, nil, err
	}
	loaded, err := compiler.LoadPacksFromFS(mem, "")
	if err != nil {
		return nil, nil, err
	}
	return loaded, mem, nil
}
