// Package external implements the invar-driver/v1alpha1 JSON-over-stdio subprocess
// LanguageDriver protocol for external language providers (e.g. invar-lang-ts, invar-lang-python).
//
// Architectural Invariant (INV-SELF-003 & INV-SELF-004): isolated from sibling drivers;
// uses controlled argv exec.CommandContext without shell interpolation.
package external

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

const ProtocolVersion = "invar-driver/v1alpha1"

// Driver delegates graph extraction to an external invar-lang-<lang> executable over JSON stdio.
type Driver struct {
	lang    string
	command []string
}

var _ ir.LanguageDriver = (*Driver)(nil)

// New constructs a subprocess LanguageDriver. When command is empty, defaults to ["invar-lang-" + lang].
func New(lang string, command []string) *Driver {
	if len(command) == 0 {
		command = []string{"invar-lang-" + lang}
	}
	return &Driver{lang: lang, command: command}
}

func (d *Driver) Language() string { return d.lang }

type driverRequest struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Action          string         `json:"action"`
	WorkspaceDir    string         `json:"workspaceDir"`
	Include         []string       `json:"include,omitempty"`
	TargetFiles     []string       `json:"targetFiles,omitempty"`
	Options         map[string]any `json:"options,omitempty"`
}

type driverGraphResponse struct {
	Language     string              `json:"language"`
	ModulePath   string              `json:"modulePath,omitempty"`
	Units        []externalUnit      `json:"units"`
	Edges        []ir.DependencyEdge `json:"edges"`
	DirectDeps   []ir.ExternalDep    `json:"directDeps,omitempty"`
	Suppressions []ir.Suppression    `json:"suppressions,omitempty"`
}

type externalUnit struct {
	ID         string        `json:"id"`
	RelDir     string        `json:"relDir,omitempty"`
	Paths      []string      `json:"paths,omitempty"`
	Visibility ir.Visibility `json:"visibility,omitempty"`
}

func (d *Driver) BuildGraph(ctx context.Context, opts ir.BuildOptions) (*ir.ProjectGraph, error) {
	bin, err := exec.LookPath(d.command[0])
	if err != nil {
		return nil, fmt.Errorf("external language driver %q not found in PATH: %w", d.command[0], err)
	}
	reqBytes, err := json.Marshal(driverRequest{
		ProtocolVersion: ProtocolVersion,
		Action:          "build_graph",
		WorkspaceDir:    opts.RootDir,
		Include:         opts.Include,
		TargetFiles:     opts.TargetFiles,
		Options:         opts.Options,
	})
	if err != nil {
		return nil, err
	}

	cmd := exec.CommandContext(ctx, bin, d.command[1:]...)
	cmd.Dir = opts.RootDir
	cmd.Stdin = bytes.NewReader(reqBytes)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s failed: %w (%s)", d.command[0], err, strings.TrimSpace(stderr.String()))
	}

	var resp driverGraphResponse
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		return nil, fmt.Errorf("decode %s JSON output: %w", d.command[0], err)
	}

	pg := ir.NewProjectGraph(d.lang, opts.RootDir)
	pg.ModulePath = resp.ModulePath
	pg.Partial = len(opts.TargetFiles) > 0
	for _, u := range resp.Units {
		relDir := u.RelDir
		if relDir == "" && len(u.Paths) > 0 {
			relDir = u.Paths[0]
		}
		if relDir == "" {
			relDir = u.ID
		}
		pg.Units[u.ID] = &ir.Unit{
			ID:         u.ID,
			RelDir:     relDir,
			Name:       u.ID,
			Language:   d.lang,
			Visibility: u.Visibility,
			Files:      u.Paths,
		}
	}
	pg.Edges = resp.Edges
	pg.DirectDeps = resp.DirectDeps
	pg.Suppressions = resp.Suppressions
	return pg, nil
}

func (d *Driver) RunSemanticChecks(_ context.Context, _ ir.SemanticCheckRequest) ([]report.Diagnostic, error) {
	return nil, nil
}
