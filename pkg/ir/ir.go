// Package ir defines the language-agnostic Universal Architecture Intermediate
// Representation shared between language/artifact drivers and the Invar core engine.
//
// Architectural Invariant (INV-SELF-001): pkg/ir imports ONLY the Go standard library.
package ir

import (
	"context"

	"github.com/LiangNing7/invar/pkg/report"
)

// Visibility classifies the export boundary of a logical code unit.
type Visibility string

const (
	VisibilityPublic   Visibility = "public"
	VisibilityInternal Visibility = "internal"
	VisibilityPrivate  Visibility = "private"
)

// EdgeKind classifies how one code unit depends on another unit or external package.
type EdgeKind string

const (
	EdgeImport    EdgeKind = "import"
	EdgeTypeRef   EdgeKind = "type_ref"
	EdgeCall      EdgeKind = "call"
	EdgeConfigRef EdgeKind = "config_ref"
)

// ProjectGraph is the normalized cross-language representation of a repository's
// units, dependency edges, manifest dependencies, suppressions, and schema artifacts.
type ProjectGraph struct {
	Language     string               `json:"language"`
	ModulePath   string               `json:"modulePath,omitempty"`
	RootDir      string               `json:"rootDir"`
	Partial      bool                 `json:"partial,omitempty"`
	Units        map[string]*Unit     `json:"units"`
	Edges        []DependencyEdge     `json:"edges"`
	DirectDeps   []ExternalDep        `json:"directDeps,omitempty"`
	Artifacts    map[string]*Artifact `json:"artifacts,omitempty"`
	Suppressions []Suppression        `json:"suppressions,omitempty"`
}

// NewProjectGraph constructs an initialized ProjectGraph.
func NewProjectGraph(language, rootDir string) *ProjectGraph {
	return &ProjectGraph{
		Language:  language,
		RootDir:   rootDir,
		Units:     make(map[string]*Unit),
		Artifacts: make(map[string]*Artifact),
	}
}

// Merge combines another ProjectGraph (e.g. from manifest or secondary language driver)
// into g deterministically.
func (g *ProjectGraph) Merge(other *ProjectGraph) {
	if other == nil {
		return
	}
	if g.ModulePath == "" && other.ModulePath != "" {
		g.ModulePath = other.ModulePath
	}
	if other.Partial {
		g.Partial = true
	}
	for k, u := range other.Units {
		g.Units[k] = u
	}
	g.Edges = append(g.Edges, other.Edges...)
	g.DirectDeps = append(g.DirectDeps, other.DirectDeps...)
	for k, a := range other.Artifacts {
		g.Artifacts[k] = a
	}
	g.Suppressions = append(g.Suppressions, other.Suppressions...)
}

// Unit represents a logical module/package/crate/workspace unit.
type Unit struct {
	ID         string          `json:"id"`         // Canonical unit ID (e.g. "github.com/org/repo/internal/foo")
	RelDir     string          `json:"relDir"`     // Slash-normalized directory relative to workspace root (e.g. "internal/foo")
	Name       string          `json:"name"`       // Local package/module name
	Language   string          `json:"language"`   // Driver language ("go", "manifest", "typescript", ...)
	Visibility Visibility      `json:"visibility"` // public | internal | private
	Files      []string        `json:"files"`      // Slash-normalized relative file paths
	Markers    []CommentMarker `json:"markers,omitempty"`
	Structs    []StructInfo    `json:"structs,omitempty"`
}

// CommentMarker records structured directive comments (e.g. "// +groupName=agent.nora.io").
type CommentMarker struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// StructInfo captures struct fields and struct tags for cross-language schema/tag invariants.
type StructInfo struct {
	Name   string            `json:"name"`
	File   string            `json:"file"`
	Line   int               `json:"line"`
	Fields []StructFieldInfo `json:"fields,omitempty"`
}

// StructFieldInfo captures a single struct field and its parsed tag keys.
type StructFieldInfo struct {
	Name    string   `json:"name"`
	TypeStr string   `json:"typeStr,omitempty"`
	Line    int      `json:"line"`
	TagKeys []string `json:"tagKeys,omitempty"`
	RawTag  string   `json:"rawTag,omitempty"`
}

// DependencyEdge records a directed dependency from a workspace Unit to another
// workspace Unit (RelTarget != "") or external package/SDK (IsExternal == true).
type DependencyEdge struct {
	FromUnit   string   `json:"fromUnit"`             // Canonical source Unit ID
	FromRelDir string   `json:"fromRelDir"`           // Relative directory of source unit
	ToTarget   string   `json:"toTarget"`             // Canonical target import/package path
	ToRelDir   string   `json:"toRelDir,omitempty"`   // Relative dir if target is inside this repo
	IsExternal bool     `json:"isExternal,omitempty"` // True when outside repo and not stdlib
	IsStdlib   bool     `json:"isStdlib,omitempty"`   // True when part of language standard library
	Kind       EdgeKind `json:"kind"`
	File       string   `json:"file"`
	Line       int      `json:"line"`
	Column     int      `json:"column,omitempty"`
}

// ExternalDep represents a direct dependency declared in a package manifest (e.g. go.mod).
type ExternalDep struct {
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
	File    string `json:"file"`
	Line    int    `json:"line,omitempty"`
}

// Suppression represents an inline lint/type suppression comment (e.g. //nolint, @ts-ignore).
type Suppression struct {
	Kind string `json:"kind"`
	Raw  string `json:"raw"`
	File string `json:"file"`
	Line int    `json:"line"`
}

// Artifact represents a structured non-code or schema file (e.g. K8s CRD YAML, Protobuf, OpenAPI).
type Artifact struct {
	Path         string            `json:"path"`
	Kind         string            `json:"kind"` // e.g. "k8s-crd", "protobuf", "yaml"
	APIGroup     string            `json:"apiGroup,omitempty"`
	APIVersion   string            `json:"apiVersion,omitempty"`
	ResourceKind string            `json:"resourceKind,omitempty"`
	Plural       string            `json:"plural,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// BuildOptions passes scope and driver-specific parameters when building a ProjectGraph.
type BuildOptions struct {
	RootDir     string
	Include     []string
	TargetFiles []string // Non-empty in T2 per-edit mode for single-package fast loading
	Options     map[string]any
}

// SemanticRuleSpec passes a compiled semantic rule to a language driver.
type SemanticRuleSpec struct {
	ID           string
	Title        string
	Severity     string
	Phase        report.Phase
	Analyzer     string
	MatchPaths   []string
	ExcludePaths []string
	Functions    []string
	Params       map[string]any
	Rationale    string
	Remediation  string
}

// SemanticCheckRequest invokes language-specific semantic/type rules.
type SemanticCheckRequest struct {
	RootDir     string
	Graph       *ProjectGraph
	TargetFiles []string
	Rules       []SemanticRuleSpec
}

// LanguageDriver extracts Universal IR and executes semantic rules for a specific language.
type LanguageDriver interface {
	Language() string
	BuildGraph(ctx context.Context, opts BuildOptions) (*ProjectGraph, error)
	RunSemanticChecks(ctx context.Context, req SemanticCheckRequest) ([]report.Diagnostic, error)
}
