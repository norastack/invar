package golang

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// MapScope finds the dependency closure of explicit package roots within
// one module. Only directories selected by the caller can enter the graph.
func MapScope(ctx context.Context, disk fs.FS, module string, roots []string, files map[string][]string) (map[string]bool, error) {
	if len(roots) == 0 || module == "" {
		return nil, fmt.Errorf("scope requires nonempty module and package roots")
	}
	todo := []string{}
	for _, raw := range roots {
		dir := strings.TrimPrefix(raw, "./")
		if !fs.ValidPath(dir) || len(files[dir]) == 0 {
			return nil, fmt.Errorf("unknown Code Map root %q", raw)
		}
		todo = append(todo, dir)
	}
	seen := map[string]bool{}
	for len(todo) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := todo[0]
		todo = todo[1:]
		if seen[dir] {
			continue
		}
		seen[dir] = true
		for _, file := range files[dir] {
			raw, err := fs.ReadFile(disk, file)
			if err != nil {
				return nil, err
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), file, raw, parser.ImportsOnly)
			if err != nil {
				return nil, err
			}
			for _, imp := range parsed.Imports {
				key, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					return nil, err
				}
				target, local := strings.CutPrefix(key, module+"/")
				if key == module {
					target, local = ".", true
				}
				if local && len(files[target]) > 0 && !seen[target] {
					todo = append(todo, path.Clean(target))
				}
			}
		}
	}
	return seen, nil
}
