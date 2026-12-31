// Package workspace resolves repository roots, Git diff scopes, canonical workspace
// content snapshots, and read-only .invar/ trees from trusted Git refs.
//
// Architectural Invariant (INV-SELF-004): all git invocations use fixed argv via exec.CommandContext.
package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/norastack/invar/internal/invar/fsx"
)

// Info captures resolved repository metadata and changed paths.
type Info struct {
	RootDir           string
	HeadCommit        string
	ChangedFiles      []string
	InvarModified     bool
	ModifiedInvarList []string
	SnapshotDigest    string
}

// Discover finds the workspace root (walking up for .invar/ or go.mod or .git) and computes
// changed files relative to baseRef (or HEAD when baseRef is empty).
func Discover(ctx context.Context, startDir, baseRef string) (*Info, error) {
	absStart, err := filepath.Abs(startDir)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace path: %w", err)
	}
	root := Root(absStart)
	info := &Info{RootDir: root}

	if head, err := runGit(ctx, root, "rev-parse", "HEAD"); err == nil {
		info.HeadCommit = strings.TrimSpace(head)
	}

	changedSet := make(map[string]struct{})
	// Git porcelain is repository-relative even when -C selects a nested
	// Go module. Scope both status and diff to this module, including deletions.
	if prefix, err := runGit(ctx, root, "rev-parse", "--show-prefix"); err == nil {
		prefix = strings.TrimSuffix(prefix, "\n")
		if status, err := runGit(ctx, root, "status", "--porcelain=v1", "-z", "--no-renames", "-uall", "--", "."); err == nil {
			for _, record := range strings.Split(status, "\x00") {
				if len(record) > 3 && strings.HasPrefix(record[3:], prefix) {
					changedSet[strings.TrimPrefix(record[3:], prefix)] = struct{}{}
				}
			}
		}
	}
	if baseRef != "" {
		if strings.HasPrefix(baseRef, "-") {
			return nil, fmt.Errorf("invalid base ref %q", baseRef)
		}
		if diff, err := runGit(ctx, root, "diff", "--name-only", "--relative", "--no-renames", "-z", baseRef, "--", "."); err == nil {
			for _, file := range strings.Split(diff, "\x00") {
				if file != "" {
					changedSet[file] = struct{}{}
				}
			}
		}
	}

	for p := range changedSet {
		info.ChangedFiles = append(info.ChangedFiles, p)
		if (p == ".invar" || strings.HasPrefix(p, ".invar/")) && !IsCodeMapData(p) {
			info.InvarModified = true
			info.ModifiedInvarList = append(info.ModifiedInvarList, p)
		}
	}
	sort.Strings(info.ChangedFiles)
	sort.Strings(info.ModifiedInvarList)

	snap, err := computeSnapshotDigest(root)
	if err != nil {
		return nil, err
	}
	info.SnapshotDigest = snap
	return info, nil
}

var ErrNoSubtree = errors.New("no contract files at revision")

// LoadGitSubtreeFS loads all files under subdir (e.g. ".invar") from a trusted Git ref
// into an immutable in-memory MemFS without touching workspace files on disk.
func LoadGitSubtreeFS(ctx context.Context, rootDir, gitRef, subdir string) (*fsx.MemFS, error) {
	if gitRef == "" {
		return nil, fmt.Errorf("trusted git ref must not be empty")
	}
	if strings.HasPrefix(gitRef, "-") {
		return nil, fmt.Errorf("invalid git ref %q", gitRef)
	}
	// Include go.mod from the same tree for historical architecture diffs.
	// Trusted verification still compares its lock to the candidate module.
	lsOut, err := runGit(ctx, rootDir, "ls-tree", "-rz", gitRef, "--", subdir, "go.mod")
	if err != nil {
		return nil, fmt.Errorf("git ls-tree %s:%s failed: %w", gitRef, subdir, err)
	}
	mem := fsx.NewMemFS()
	count := 0
	for _, line := range strings.Split(lsOut, "\x00") {
		if line == "" {
			continue
		}
		meta, rel, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || !strings.HasPrefix(fields[0], "100") || fields[1] != "blob" || (rel != "go.mod" && !strings.HasPrefix(rel, subdir+"/")) {
			return nil, fmt.Errorf("invalid trusted contract file %q at %s", rel, gitRef)
		}
		blob, err := runGitBytes(ctx, rootDir, "cat-file", "blob", fields[2])
		if err != nil {
			return nil, fmt.Errorf("read %s:%s: %w", gitRef, rel, err)
		}
		if err := mem.WriteFile(filepath.ToSlash(rel), blob, 0o644); err != nil {
			return nil, err
		}
		if rel != "go.mod" {
			count++
		}
	}
	if count == 0 {
		return nil, fmt.Errorf("%w: %s in %q", ErrNoSubtree, subdir, gitRef)
	}
	return mem, nil
}

// Root returns the nearest module or repository without computing a project snapshot.
func Root(start string) string {
	cur := start
	if fi, err := os.Stat(cur); err == nil && !fi.IsDir() {
		cur = filepath.Dir(cur)
	}
	for {
		for _, marker := range []string{".invar", "go.mod", ".git"} {
			if _, err := os.Stat(filepath.Join(cur, marker)); err == nil {
				return cur
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return start
		}
		cur = parent
	}
}

func computeSnapshotDigest(rootDir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "_output", "node_modules", "vendor", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(rootDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		// Hash link text, never read a link target or block on a FIFO.
		if d.Type()&fs.ModeSymlink != 0 {
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%s:link:%x\n", relSlash, sha256.Sum256([]byte(link)))
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		file, err := os.Open(p)
		if err != nil {
			return err
		}
		sum := sha256.New()
		_, err = io.Copy(sum, file)
		file.Close()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s:%x\n", relSlash, sum.Sum(nil))
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("compute workspace snapshot: %w", err)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	b, err := runGitBytes(ctx, dir, args...)
	return string(b), err
}

func runGitBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}
