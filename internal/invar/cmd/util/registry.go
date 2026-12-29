// Package util provides grouped Cobra command registration, IOStreams abstraction,
// Complete/Validate/Run helpers, and deterministic exit-code errors (modeled cleanly
// after harness/cmd/util without external framework bloat).
package util

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/norastack/invar/pkg/engine"
	"github.com/norastack/invar/pkg/report"
)

// IOStreams decouples stdout (machine JSON/SARIF) and stderr (human logs/errors).
type IOStreams struct {
	In     io.Reader
	Out    io.Writer
	ErrOut io.Writer
}

// StandardIOStreams returns process stdin/stdout/stderr.
func StandardIOStreams() IOStreams {
	return IOStreams{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr}
}

// ExitError wraps an intended process exit code without calling os.Exit inside libraries.
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

// Factory provides shared Engine construction to all subcommands.
type Factory interface {
	Engine() *engine.Engine
	WorkDir() string
}

type defaultFactory struct {
	eng     *engine.Engine
	workDir string
}

// NewFactory creates a default Factory backed by eng.
func NewFactory(eng *engine.Engine, workDir string) Factory {
	if workDir == "" {
		workDir, _ = os.Getwd()
	}
	return &defaultFactory{eng: eng, workDir: workDir}
}

func (f *defaultFactory) Engine() *engine.Engine { return f.eng }
func (f *defaultFactory) WorkDir() string        { return f.workDir }

// GroupID identifies a CLI command group in --help output.
type GroupID string

const (
	GroupGovernance GroupID = "governance"
	GroupPacks      GroupID = "packs"
	GroupInspect    GroupID = "inspect"
	GroupAI         GroupID = "ai"
	GroupOther      GroupID = "other"
)

// CommandConstructor instantiates one Cobra subcommand.
type CommandConstructor func(f Factory, ioStreams IOStreams) *cobra.Command

type regEntry struct {
	group GroupID
	ctor  CommandConstructor
}

var globalRegistry []regEntry

// Register registers a subcommand constructor into its display group at init() time.
func Register(group GroupID, ctor CommandConstructor) {
	globalRegistry = append(globalRegistry, regEntry{group: group, ctor: ctor})
}

// BuildRegistered instantiates and binds all registered commands onto root.
func BuildRegistered(root *cobra.Command, f Factory, ioStreams IOStreams) {
	root.AddGroup(
		&cobra.Group{ID: string(GroupGovernance), Title: "Enforcement & Governance Gates:"},
		&cobra.Group{ID: string(GroupPacks), Title: "PatternPacks & Slot Scaffolding:"},
		&cobra.Group{ID: string(GroupInspect), Title: "Architecture, Conventions & Feature Inspection:"},
		&cobra.Group{ID: string(GroupAI), Title: "AI Coding Agent & IDE Integration:"},
		&cobra.Group{ID: string(GroupOther), Title: "Other Commands:"},
	)
	for _, item := range globalRegistry {
		sub := item.ctor(f, ioStreams)
		if sub == nil {
			continue
		}
		sub.GroupID = string(item.group)
		sub.SilenceUsage = true
		sub.SilenceErrors = true
		root.AddCommand(sub)
	}
}

// ValidateTrustedFlag distinguishes an omitted flag from an empty CI variable.
func ValidateTrustedFlag(cmd *cobra.Command) error {
	if flag := cmd.Flag("trusted-policy-ref"); flag != nil && flag.Changed && strings.TrimSpace(flag.Value.String()) == "" {
		return &ExitError{Code: report.ExitIncomplete, Msg: "--trusted-policy-ref requires a nonempty Git revision"}
	}
	return nil
}
