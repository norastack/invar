package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/norastack/invar/internal/invar/fsx"
)

// SelectedModule runs only during dependency preparation. Isolate go.sum writes
// (including downloads) from the project and reject local replacements before resolution.
type SelectedModule struct {
	Path, Version, Dir, Sum string
	Replace                 *SelectedModule
}

func ResolveModule(ctx context.Context, root, name string, download bool) (SelectedModule, error) {
	var result SelectedModule
	tmp, err := os.MkdirTemp("", "invar-module-*")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(tmp)
	for _, file := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join(root, file))
		if file == "go.sum" && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return result, err
		}
		if err := os.WriteFile(filepath.Join(tmp, file), data, 0600); err != nil {
			return result, err
		}
	}
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, fsx.ResolveGoBin(), args...)
		cmd.Dir = tmp
		cmd.Env = append(fsx.EnvWithGoPath(root), "GOWORK=off", "GOTOOLCHAIN=local", "GOFLAGS=")
		data, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("resolve %s with go %s in %s: %w (check module graph and checksums)", name, args[0], root, err)
		}
		return json.Unmarshal(data, &result)
	}
	if err := run("list", "-mod=readonly", "-m", "-json", "--", name); err != nil {
		return result, err
	}
	if result.Path != name || result.Version == "" || result.Replace != nil {
		return result, fmt.Errorf("%s: expected an unreplaced selected module version", name)
	}
	if download {
		if err := run("mod", "download", "-json", name+"@"+result.Version); err != nil {
			return result, err
		}
		if result.Dir == "" || result.Sum == "" {
			return result, fmt.Errorf("%s: missing verified module source", name)
		}
	}
	return result, nil
}

var gitRef = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]*$`)

// GitAssets fetches into a private bare repository. No checkout, hooks,
// submodules, filters, or project-local Git configuration are used.
func GitAssets(ctx context.Context, root, source, ref, subdir string, load func(func(string) ([]byte, error)) error) (string, error) {
	if !gitRef.MatchString(ref) || strings.Contains(ref, "..") {
		return "", fmt.Errorf("invalid revision %q", ref)
	}
	if strings.HasPrefix(source, "https://") {
		u, err := url.Parse(source)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "", fmt.Errorf("expected a credential-free HTTPS Git source")
		}
	} else {
		if strings.Contains(source, ":") || strings.HasPrefix(source, "-") {
			return "", fmt.Errorf("expected a Git directory or HTTPS URL")
		}
		if !filepath.IsAbs(source) {
			source = filepath.Join(root, source)
		}
		info, err := os.Stat(source)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("Git source must be a directory")
		}
	}
	tmp, err := os.MkdirTemp("", "invar-git-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	git := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = tmp
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + tmp, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file:https"}
		b, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git %s revision %q: %w", args[0], ref, err)
		}
		return b, nil
	}
	if _, err := git("init", "--bare", "--quiet"); err != nil {
		return "", err
	}
	if _, err := git("fetch", "--no-tags", "--depth=1", "--", source, ref); err != nil {
		return "", err
	}
	sha, err := git("rev-parse", "FETCH_HEAD^{commit}")
	if err != nil {
		return "", err
	}
	rev := strings.TrimSpace(string(sha))
	entries, err := git("ls-tree", "-rz", rev, "--", ":(literal)"+subdir+"/")
	if err != nil {
		return "", err
	}
	blobs := map[string]string{}
	for _, line := range strings.Split(string(entries), "\x00") {
		meta, file, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if ok && len(fields) == 3 && strings.HasPrefix(fields[0], "100") && fields[1] == "blob" && strings.HasPrefix(file, subdir+"/") {
			blobs[strings.TrimPrefix(file, subdir+"/")] = fields[2]
		}
	}
	return rev, load(func(file string) ([]byte, error) {
		id, ok := blobs[file]
		if !ok {
			return nil, fmt.Errorf("missing regular file %s/%s at %s (links forbidden)", subdir, file, rev)
		}
		return git("cat-file", "blob", id)
	})
}
