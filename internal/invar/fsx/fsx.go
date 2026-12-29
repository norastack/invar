// Package fsx provides a minimal read/write filesystem abstraction with both
// OS-backed and in-memory implementations so scaffolding, IDE injection,
// --dry-run previews, and in-memory PatternPack golden tests share identical code.
//
// Architectural Invariant (INV-SELF-002 / INV-SELF-004): zero Go AST/compiler or exec imports.
package fsx

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// FS abstracts workspace-relative read/write operations using slash-separated relative paths.
type FS interface {
	ReadFile(relPath string) ([]byte, error)
	WriteFile(relPath string, data []byte, perm fs.FileMode) error
	MkdirAll(relDir string, perm fs.FileMode) error
	Exists(relPath string) (bool, error)
	WalkFiles(rootRel string, fn func(relPath string, data []byte) error) error
}

// GlobalHomeDir resolves the user's global Invar architecture memory directory.
// It honors $INVAR_HOME when set (enabling hermetic test isolation) and defaults to ~/.invar.
func GlobalHomeDir() string {
	if custom := strings.TrimSpace(os.Getenv("INVAR_HOME")); custom != "" {
		if abs, err := filepath.Abs(custom); err == nil {
			return abs
		}
		return custom
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".invar")
}

// ResolveGoBin locates the `go` executable across $PATH, $GOROOT, and common
// version-manager / OS locations without importing os/exec or hardcoding user paths.
func ResolveGoBin() string {
	exe := "go"
	if runtime.GOOS == "windows" {
		exe = "go.exe"
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, exe)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	var candidates []string
	if goroot := strings.TrimSpace(os.Getenv("GOROOT")); goroot != "" {
		candidates = append(candidates, filepath.Join(goroot, "bin", exe))
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		candidates = append(candidates,
			filepath.Join(home, ".g", "go", "bin", exe),
			filepath.Join(home, ".asdf", "shims", exe),
			filepath.Join(home, ".local", "share", "mise", "shims", exe),
			filepath.Join(home, "sdk", "go", "bin", exe),
		)
	}
	candidates = append(candidates,
		filepath.Join("/usr/local/go/bin", exe),
		filepath.Join("/opt/homebrew/bin", exe),
	)
	for _, cand := range candidates {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return exe
}

// EnvWithGoPath returns os.Environ() with ResolveGoBin()'s directory prepended to PATH
// (and enclosing GOPATH inferred when unset) so go/packages and verifiers succeed inside
// minimal GUI IDE, MCP stdio, or Git hook environments.
func EnvWithGoPath(hintDirs ...string) []string {
	env := os.Environ()
	goBin := ResolveGoBin()
	goDir := filepath.Dir(goBin)

	curPath := os.Getenv("PATH")
	newPath := curPath
	if goDir != "." && goDir != "" {
		if curPath != "" {
			newPath = goDir + string(os.PathListSeparator) + curPath
		} else {
			newPath = goDir
		}
	}

	out := make([]string, 0, len(env)+2)
	replacedPath := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			out = append(out, "PATH="+newPath)
			replacedPath = true
		} else {
			out = append(out, kv)
		}
	}
	if !replacedPath && newPath != "" {
		out = append(out, "PATH="+newPath)
	}

	if strings.TrimSpace(os.Getenv("GOPATH")) == "" && strings.TrimSpace(os.Getenv("GOMODCACHE")) == "" {
		if inferred := inferEnclosingGOPATH(hintDirs...); inferred != "" {
			out = append(out, "GOPATH="+inferred)
		}
	}
	return out
}

// EnsureGoEnv populates process-level PATH (if `go` is outside minimal GUI/Hook PATH)
// and GOPATH (if unset inside an enclosing <gopath>/src/... workspace).
// Call once at CLI/MCP startup before spawning concurrent goroutines.
func EnsureGoEnv(cliArgs ...string) {
	goBin := ResolveGoBin()
	goDir := filepath.Dir(goBin)
	if goDir != "." && goDir != "" {
		curPath := os.Getenv("PATH")
		hasDir := false
		for _, p := range filepath.SplitList(curPath) {
			if p == goDir {
				hasDir = true
				break
			}
		}
		if !hasDir {
			if curPath != "" {
				_ = os.Setenv("PATH", goDir+string(os.PathListSeparator)+curPath)
			} else {
				_ = os.Setenv("PATH", goDir)
			}
		}
	}

	var hints []string
	for i := 0; i < len(cliArgs); i++ {
		arg := cliArgs[i]
		if (arg == "-C" || arg == "--workdir") && i+1 < len(cliArgs) {
			hints = append(hints, cliArgs[i+1])
			i++
		} else if strings.HasPrefix(arg, "--workdir=") {
			hints = append(hints, strings.TrimPrefix(arg, "--workdir="))
		}
	}
	if strings.TrimSpace(os.Getenv("GOPATH")) == "" && strings.TrimSpace(os.Getenv("GOMODCACHE")) == "" {
		if inferred := inferEnclosingGOPATH(hints...); inferred != "" {
			_ = os.Setenv("GOPATH", inferred)
		}
	}
}

func inferEnclosingGOPATH(hintDirs ...string) string {
	var dirs []string
	dirs = append(dirs, hintDirs...)
	if wd, err := os.Getwd(); err == nil && wd != "" {
		dirs = append(dirs, wd)
	}
	sep := string(filepath.Separator) + "src" + string(filepath.Separator)
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		abs, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		if idx := strings.Index(abs+string(filepath.Separator), sep); idx > 0 {
			cand := abs[:idx]
			if st, statErr := os.Stat(filepath.Join(cand, "pkg", "mod")); statErr == nil && st.IsDir() {
				return cand
			}
		}
	}
	return ""
}

// OsFS implements FS rooted at a concrete directory on disk, preventing path traversal outside root.
type OsFS struct {
	root string
}

// NewOsFS creates an OsFS rooted at rootDir.
func NewOsFS(rootDir string) (*OsFS, error) {
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("resolve root dir: %w", err)
	}
	return &OsFS{root: abs}, nil
}

// Root returns the absolute root path.
func (o *OsFS) Root() string { return o.root }

func (o *OsFS) resolve(relPath string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(relPath, "/")))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes workspace root", relPath)
	}
	return filepath.Join(o.root, clean), nil
}

func (o *OsFS) ReadFile(relPath string) ([]byte, error) {
	full, err := o.resolve(relPath)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(full)
}

func (o *OsFS) WriteFile(relPath string, data []byte, perm fs.FileMode) error {
	full, err := o.resolve(relPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return fmt.Errorf("mkdir parent for %s: %w", relPath, err)
	}
	if err := os.WriteFile(full, data, perm); err != nil {
		return err
	}
	if perm&0o111 != 0 {
		if err := os.Chmod(full, perm); err != nil {
			return fmt.Errorf("chmod %s: %w", relPath, err)
		}
	}
	return nil
}

func (o *OsFS) MkdirAll(relDir string, perm fs.FileMode) error {
	full, err := o.resolve(relDir)
	if err != nil {
		return err
	}
	return os.MkdirAll(full, perm)
}

func (o *OsFS) Exists(relPath string) (bool, error) {
	full, err := o.resolve(relPath)
	if err != nil {
		return false, err
	}
	_, statErr := os.Stat(full)
	if statErr == nil {
		return true, nil
	}
	if errors.Is(statErr, fs.ErrNotExist) {
		return false, nil
	}
	return false, statErr
}

func (o *OsFS) WalkFiles(rootRel string, fn func(relPath string, data []byte) error) error {
	start, err := o.resolve(rootRel)
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(start); errors.Is(statErr, fs.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(start, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "_output" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(o.root, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return fn(filepath.ToSlash(rel), data)
	})
}

// MemFS implements an in-memory concurrency-safe FS for --dry-run, trusted Git policy loading, and pack tests.
type MemFS struct {
	mu    sync.RWMutex
	files map[string][]byte
}

// NewMemFS creates an empty MemFS.
func NewMemFS() *MemFS {
	return &MemFS{files: make(map[string][]byte)}
}

// CloneFromOverlay creates a MemFS backed by reading existing files from base when not yet written in memory.
type OverlayFS struct {
	base FS
	mem  *MemFS
}

// NewOverlayFS wraps base so writes stay in memory while reads see memory-over-base (--dry-run).
func NewOverlayFS(base FS) *OverlayFS {
	return &OverlayFS{base: base, mem: NewMemFS()}
}

func normRel(p string) (string, error) {
	clean := path.Clean(strings.TrimPrefix(filepath.ToSlash(p), "/"))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path %q escapes root", p)
	}
	if clean == "." {
		return "", nil
	}
	return clean, nil
}

func (m *MemFS) ReadFile(relPath string) ([]byte, error) {
	k, err := normRel(relPath)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.files[k]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: k, Err: fs.ErrNotExist}
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out, nil
}

func (m *MemFS) WriteFile(relPath string, data []byte, _ fs.FileMode) error {
	k, err := normRel(relPath)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]byte, len(data))
	copy(cp, data)
	m.files[k] = cp
	return nil
}

func (m *MemFS) MkdirAll(relDir string, _ fs.FileMode) error {
	_, err := normRel(relDir)
	return err
}

func (m *MemFS) Exists(relPath string) (bool, error) {
	k, err := normRel(relPath)
	if err != nil {
		return false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.files[k]; ok {
		return true, nil
	}
	prefix := k + "/"
	for fk := range m.files {
		if strings.HasPrefix(fk, prefix) {
			return true, nil
		}
	}
	return false, nil
}

func (m *MemFS) WalkFiles(rootRel string, fn func(relPath string, data []byte) error) error {
	prefix, err := normRel(rootRel)
	if err != nil {
		return err
	}
	m.mu.RLock()
	keys := make([]string, 0, len(m.files))
	for k := range m.files {
		if prefix == "" || k == prefix || strings.HasPrefix(k, prefix+"/") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	snapshots := make(map[string][]byte, len(keys))
	for _, k := range keys {
		b := m.files[k]
		cp := make([]byte, len(b))
		copy(cp, b)
		snapshots[k] = cp
	}
	m.mu.RUnlock()

	for _, k := range keys {
		if err := fn(k, snapshots[k]); err != nil {
			return err
		}
	}
	return nil
}

// Files returns all stored relative file paths sorted alphabetically.
func (m *MemFS) Files() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.files))
	for k := range m.files {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// MaterializeToDisk flushes all in-memory files into a temporary directory on disk (e.g. for go/packages testing).
func (m *MemFS) MaterializeToDisk(dir string) error {
	return m.WalkFiles("", func(relPath string, data []byte) error {
		target := filepath.Join(dir, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

// ReplaceFile keeps the write beneath root even when a parent changes
// after preflight. Rename a private sibling instead of truncating a file
// that might also be linked outside the workspace.
func (o *OsFS) ReplaceFile(rel string, data []byte, perm fs.FileMode) error {
	if !fs.ValidPath(rel) || !filepath.IsLocal(filepath.FromSlash(rel)) || rel == "." {
		return fmt.Errorf("invalid output %q", rel)
	}
	root, err := os.OpenRoot(o.root)
	if err != nil {
		return err
	}
	defer root.Close()
	file := filepath.FromSlash(rel)
	dir := filepath.Dir(file)
	if err := root.MkdirAll(dir, 0755); err != nil {
		return err
	}
	if info, err := root.Lstat(file); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("expected regular file: %s", rel)
		}
		perm = info.Mode().Perm()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	name := filepath.Join(dir, ".invar-"+rand.Text())
	tmp, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return root.Rename(name, file)
}

// Flush persists only staged files after all template and anchor checks succeed.
func (o *OverlayFS) Flush() error {
	var written []string
	write := o.base.WriteFile
	if disk, ok := o.base.(*OsFS); ok {
		write = disk.ReplaceFile
	}
	return o.mem.WalkFiles("", func(rel string, data []byte) error {
		if err := write(rel, data, 0644); err != nil {
			return fmt.Errorf("write %s after %v: %w (review the written files and restore from version control before retrying)", rel, written, err)
		}
		written = append(written, rel)
		return nil
	})
}

func (o *OverlayFS) ReadFile(relPath string) ([]byte, error) {
	if b, err := o.mem.ReadFile(relPath); err == nil {
		return b, nil
	}
	return o.base.ReadFile(relPath)
}

func (o *OverlayFS) WriteFile(relPath string, data []byte, perm fs.FileMode) error {
	return o.mem.WriteFile(relPath, data, perm)
}

func (o *OverlayFS) MkdirAll(relDir string, perm fs.FileMode) error {
	return o.mem.MkdirAll(relDir, perm)
}

func (o *OverlayFS) Exists(relPath string) (bool, error) {
	ok, err := o.mem.Exists(relPath)
	if err != nil || ok {
		return ok, err
	}
	return o.base.Exists(relPath)
}

func (o *OverlayFS) WalkFiles(rootRel string, fn func(relPath string, data []byte) error) error {
	merged := make(map[string][]byte)
	if err := o.base.WalkFiles(rootRel, func(relPath string, data []byte) error {
		merged[relPath] = data
		return nil
	}); err != nil {
		return err
	}
	if err := o.mem.WalkFiles(rootRel, func(relPath string, data []byte) error {
		merged[relPath] = data
		return nil
	}); err != nil {
		return err
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := fn(k, merged[k]); err != nil {
			return err
		}
	}
	return nil
}

// OpKind describes what FileManager did to a target path.
type OpKind string

const (
	OpCreated   OpKind = "CREATED"
	OpUpdated   OpKind = "UPDATED"
	OpSkipped   OpKind = "SKIPPED"
	OpUnchanged OpKind = "UNCHANGED"
)

// FileOp records one file operation performed by FileManager.
type FileOp struct {
	Kind      OpKind
	Path      string
	Note      string
	Timestamp time.Time
}

// FileManager wraps FS with safe overwrite semantics (modeled after harness/file, cleanly decoupled).
type FileManager struct {
	fs     FS
	force  bool
	dryRun bool
	ops    []FileOp
}

// NewFileManager constructs a FileManager. When dryRun is true, writes land in an OverlayFS.
func NewFileManager(target FS, force, dryRun bool) *FileManager {
	if dryRun {
		target = NewOverlayFS(target)
	}
	return &FileManager{fs: target, force: force, dryRun: dryRun}
}

// FS returns the underlying (or overlay) filesystem.
func (fm *FileManager) FS() FS { return fm.fs }

// Ops returns recorded operations in execution order.
func (fm *FileManager) Ops() []FileOp { return append([]FileOp(nil), fm.ops...) }

// WriteManaged writes content to relPath respecting skipIfExists and force flags.
func (fm *FileManager) WriteManaged(relPath string, content []byte, skipIfExists bool) (OpKind, error) {
	exists, err := fm.fs.Exists(relPath)
	if err != nil {
		return "", err
	}
	if exists {
		existing, readErr := fm.fs.ReadFile(relPath)
		if readErr == nil && bytes.Equal(existing, content) {
			fm.record(OpUnchanged, relPath)
			return OpUnchanged, nil
		}
		if skipIfExists || !fm.force {
			fm.record(OpSkipped, relPath)
			return OpSkipped, nil
		}
		if err := fm.fs.WriteFile(relPath, content, 0o644); err != nil {
			return "", err
		}
		fm.record(OpUpdated, relPath)
		return OpUpdated, nil
	}
	if err := fm.fs.WriteFile(relPath, content, 0o644); err != nil {
		return "", err
	}
	fm.record(OpCreated, relPath)
	return OpCreated, nil
}

// WriteAlways writes content regardless of force (used for idempotent merge operations like .mcp.json / AGENTS.md).
func (fm *FileManager) WriteAlways(relPath string, content []byte) (OpKind, error) {
	return fm.WriteAlwaysMode(relPath, content, 0o644)
}

// WriteAlwaysMode writes content with an explicit permission mode regardless of force.
func (fm *FileManager) WriteAlwaysMode(relPath string, content []byte, perm fs.FileMode) (OpKind, error) {
	exists, err := fm.fs.Exists(relPath)
	if err != nil {
		return "", err
	}
	if exists {
		existing, readErr := fm.fs.ReadFile(relPath)
		if readErr == nil && bytes.Equal(existing, content) {
			fm.record(OpUnchanged, relPath)
			return OpUnchanged, nil
		}
		if err := fm.fs.WriteFile(relPath, content, perm); err != nil {
			return "", err
		}
		fm.record(OpUpdated, relPath)
		return OpUpdated, nil
	}
	if err := fm.fs.WriteFile(relPath, content, perm); err != nil {
		return "", err
	}
	fm.record(OpCreated, relPath)
	return OpCreated, nil
}

// Record appends a custom file operation with an optional human-readable note.
func (fm *FileManager) Record(kind OpKind, relPath, note string) {
	fm.ops = append(fm.ops, FileOp{
		Kind:      kind,
		Path:      relPath,
		Note:      note,
		Timestamp: time.Now().UTC(),
	})
}

func (fm *FileManager) record(kind OpKind, p string) {
	fm.Record(kind, p, "")
}
