package golang_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/driver/golang"
	"github.com/norastack/invar/pkg/ir"
	"github.com/norastack/invar/pkg/report"
)

func TestGolangDriverSemanticAnalyzers(t *testing.T) {
	tmp := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module example.com/semtest\n\ngo 1.24\n")
	write("pkg/apis/demo/types.go", `package demo

// InternalType must not carry json tags.
type InternalType struct {
	Name string `+"`json:\"name\"`"+`
	Count int
}
`)
	write("internal/svc/bad.go", `package svc

import (
	"context"
	"fmt"
	stdlog "log"
	sleepalias "time"

	"example.com/semtest/pkg/apis/demo"
)

//nolint:errcheck
type MyErr struct{ Msg string }

func (e *MyErr) Error() string { return e.Msg }

type BadHolder struct {
	Ctx context.Context
}

func Reconcile(name string, ctx context.Context, obj *demo.InternalType) error {
	sleepalias.Sleep(0)
	stdlog.Println("reconciling", name)
	obj.Count = 42
	if name == "boom" {
		panic("boom")
	}
	if name == "wrap" {
		base := fmt.Errorf("root")
		return fmt.Errorf("failed: %v", base)
	}
	var typedErr *MyErr
	return typedErr
}
`)

	drv := golang.New()
	ctx := context.Background()
	pg, err := drv.BuildGraph(ctx, ir.BuildOptions{RootDir: tmp})
	if err != nil {
		t.Fatalf("BuildGraph failed: %v", err)
	}
	if len(pg.Suppressions) != 1 {
		t.Fatalf("expected 1 //nolint suppression, got %d", len(pg.Suppressions))
	}

	rules := []ir.SemanticRuleSpec{
		{ID: "R-PANIC", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.no-panic"},
		{ID: "R-WRAP", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.error-wrap"},
		{ID: "R-CTX", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.context-usage"},
		{ID: "R-TYPEDNIL", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.typed-nil-return"},
		{ID: "R-LOG", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.structured-logging"},
		{
			ID:        "R-SLEEP",
			Severity:  report.SeverityError,
			Phase:     report.PhasePerEdit,
			Analyzer:  "go.forbidden-call",
			Functions: []string{"Reconcile"},
			Params:    map[string]any{"symbols": []string{"time.Sleep"}},
		},
		{
			ID:       "R-OWNER",
			Severity: report.SeverityError,
			Phase:    report.PhasePerEdit,
			Analyzer: "go.field-ownership",
			Params: map[string]any{
				"targetType":      "example.com/semtest/pkg/apis/demo.InternalType",
				"fields":          []string{"Count"},
				"allowedPackages": []string{"example.com/semtest/internal/owner"},
			},
		},
		{
			ID:         "R-TAGS",
			Severity:   report.SeverityError,
			Phase:      report.PhasePerEdit,
			Analyzer:   "go.struct-tags",
			MatchPaths: []string{"pkg/apis/demo/*.go"},
			Params:     map[string]any{"forbidTags": []string{"json"}},
		},
		{
			ID:         "R-MARKER",
			Severity:   report.SeverityError,
			Phase:      report.PhasePerEdit,
			Analyzer:   "go.comment-marker",
			MatchPaths: []string{"pkg/apis/demo/*.go"},
			Params:     map[string]any{"requireMarkerRegex": `\+groupName=demo\.nora\.io`},
		},
	}

	diags, err := drv.RunSemanticChecks(ctx, ir.SemanticCheckRequest{
		RootDir: tmp,
		Graph:   pg,
		Rules:   rules,
	})
	if err != nil {
		t.Fatalf("RunSemanticChecks failed: %v", err)
	}

	seen := make(map[string]int)
	for _, d := range diags {
		seen[d.RuleID]++
	}
	for _, want := range []string{"R-PANIC", "R-WRAP", "R-CTX", "R-TYPEDNIL", "R-LOG", "R-SLEEP", "R-OWNER", "R-TAGS", "R-MARKER"} {
		if seen[want] == 0 {
			t.Errorf("expected diagnostic from %s, got counts: %v", want, seen)
		}
	}
	if seen["R-CTX"] != 2 {
		t.Errorf("expected 2 context violations (struct field + 2nd param), got %d", seen["R-CTX"])
	}
}

func TestGolangDriverDomainSemanticAnalyzers(t *testing.T) {
	tmp := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module example.com/domaintest\n\ngo 1.24\n")
	write("pkg/apis/agent/types.go", `package agent

type SandboxSpec struct {
	Image    string
	Replicas int32
}

type SandboxStatus struct {
	ObservedGeneration int64
	Phase              string
}

type Sandbox struct {
	Name       string
	Generation int64
	Finalizers []string
	Spec       SandboxSpec
	Status     SandboxStatus
}

type ChildPodSpec struct {
	Image string
}

type ChildPod struct {
	Spec ChildPodSpec
}
`)

	// 1. Bad controller: mutates primary Spec, calls time.Sleep, and calls root Update after mutating Status
	write("internal/controller/badctrl/controller.go", `package badctrl

import (
	"context"
	"time"

	"example.com/domaintest/pkg/apis/agent"
)

type StatusWriter interface {
	Update(ctx context.Context, obj *agent.Sandbox) error
}

type Client interface {
	Get(ctx context.Context, key string, obj *agent.Sandbox) error
	Update(ctx context.Context, obj *agent.Sandbox) error
	Status() StatusWriter
}

type Reconciler struct{ client Client }

func (r *Reconciler) Reconcile(ctx context.Context, reqKey string) error {
	obj := &agent.Sandbox{}
	if err := r.client.Get(ctx, reqKey, obj); err != nil {
		return err
	}
	// Allowed: mutating a child Pod's Spec must NOT trigger false positive!
	pod := &agent.ChildPod{}
	pod.Spec.Image = obj.Spec.Image

	// Violation 1: mutating primary resource Spec
	obj.Spec.Replicas = 3
	// Violation 2: time.Sleep inside controller
	time.Sleep(time.Millisecond)
	// Violation 3: mutating Status then calling root r.client.Update instead of r.client.Status().Update
	obj.Status.Phase = "Running"
	return r.client.Update(ctx, obj)
}
`)

	// 2. Good controller: 2-step finalizer root Update BEFORE Status mutation, then Status().Update
	write("internal/controller/goodctrl/controller.go", `package goodctrl

import (
	"context"

	"example.com/domaintest/pkg/apis/agent"
)

type StatusWriter interface {
	Update(ctx context.Context, obj *agent.Sandbox) error
}

type Client interface {
	Get(ctx context.Context, key string, obj *agent.Sandbox) error
	Update(ctx context.Context, obj *agent.Sandbox) error
	Status() StatusWriter
}

type Reconciler struct{ client Client }

func (r *Reconciler) Reconcile(ctx context.Context, reqKey string) error {
	obj := &agent.Sandbox{}
	if err := r.client.Get(ctx, reqKey, obj); err != nil {
		return err
	}
	if len(obj.Finalizers) == 0 {
		obj.Finalizers = append(obj.Finalizers, "sandbox.finalizer")
		return r.client.Update(ctx, obj)
	}
	pod := &agent.ChildPod{}
	pod.Spec.Image = obj.Spec.Image
	obj.Status.ObservedGeneration = obj.Generation
	obj.Status.Phase = "Ready"
	return r.client.Status().Update(ctx, obj)
}
`)

	// 3. Bad & Good REST Strategies
	write("internal/apiserver/registry/sandbox/bad_strategy.go", `package sandbox

import (
	"context"

	"example.com/domaintest/pkg/apis/agent"
)

type badStrategy struct{}

func (badStrategy) PrepareForCreate(ctx context.Context, obj *agent.Sandbox) {
	obj.Generation = 1 // forgot to clear obj.Status!
}

func (badStrategy) PrepareForUpdate(ctx context.Context, obj, old *agent.Sandbox) {
	obj.Generation = old.Generation + 1 // forgot obj.Status = old.Status!
}

type badStatusStrategy struct{}

func (badStatusStrategy) PrepareForUpdate(ctx context.Context, obj, old *agent.Sandbox) {
	_ = old // forgot obj.Spec = old.Spec!
}
`)

	write("internal/apiserver/registry/good/strategy.go", `package good

import (
	"context"

	"example.com/domaintest/pkg/apis/agent"
)

type strategy struct{}

func (strategy) PrepareForCreate(ctx context.Context, obj *agent.Sandbox) {
	obj.Status = agent.SandboxStatus{}
	obj.Generation = 1
}

func (strategy) PrepareForUpdate(ctx context.Context, obj, old *agent.Sandbox) {
	obj.Status = old.Status
}

type statusStrategy struct{}

func ResetObjectMetaForStatus(obj, old *agent.Sandbox) {
	_ = obj
	_ = old
}

func (statusStrategy) PrepareForUpdate(ctx context.Context, obj, old *agent.Sandbox) {
	obj.Spec = old.Spec
	ResetObjectMetaForStatus(obj, old)
}
`)

	// 4. Stdio hygiene & slog KV checks
	write("internal/mcp/tool/bad_tool.go", `package tool

import (
	"fmt"
	"log/slog"
	"os"
)

func maskSecret(s string) string { return "***" }

func HandleCall(rawToken string) {
	fmt.Println("polluting jsonrpc stdout")
	_, _ = os.Stdout.Write([]byte("raw"))
	slog.Info("bad camel key and raw secret", "accessToken", rawToken)
	slog.Warn("dangling odd key", "request_id")
	slog.Info("properly redacted", "access_token", maskSecret(rawToken))
}
`)

	drv := golang.New()
	ctx := context.Background()
	pg, err := drv.BuildGraph(ctx, ir.BuildOptions{RootDir: tmp})
	if err != nil {
		t.Fatalf("BuildGraph failed: %v", err)
	}

	rules := []ir.SemanticRuleSpec{
		{
			ID:         "R-K8S-RECONCILER",
			Severity:   report.SeverityError,
			Phase:      report.PhasePerEdit,
			Analyzer:   "go.k8s-reconciler",
			MatchPaths: []string{"internal/controller/**/*.go"},
		},
		{
			ID:         "R-K8S-STRATEGY",
			Severity:   report.SeverityError,
			Phase:      report.PhasePerEdit,
			Analyzer:   "go.k8s-strategy",
			MatchPaths: []string{"internal/apiserver/registry/**/*.go"},
		},
		{
			ID:         "R-STDIO",
			Severity:   report.SeverityError,
			Phase:      report.PhasePerEdit,
			Analyzer:   "go.stdio-hygiene",
			MatchPaths: []string{"internal/mcp/**/*.go"},
		},
		{
			ID:         "R-SLOG",
			Severity:   report.SeverityError,
			Phase:      report.PhasePerEdit,
			Analyzer:   "go.slog-kv",
			MatchPaths: []string{"internal/mcp/**/*.go"},
		},
	}

	diags, err := drv.RunSemanticChecks(ctx, ir.SemanticCheckRequest{
		RootDir: tmp,
		Graph:   pg,
		Rules:   rules,
	})
	if err != nil {
		t.Fatalf("RunSemanticChecks failed: %v", err)
	}

	counts := make(map[string]int)
	for _, d := range diags {
		if d.Path == "internal/controller/goodctrl/controller.go" || d.Path == "internal/apiserver/registry/good/strategy.go" {
			t.Errorf("unexpected false positive in clean file %s:%d: [%s] %s", d.Path, d.Line, d.RuleID, d.Message)
		}
		counts[d.RuleID]++
	}

	if counts["R-K8S-RECONCILER"] != 3 {
		t.Errorf("expected 3 R-K8S-RECONCILER diagnostics (Spec mutation, Sleep, root Update after Status), got %d: %+v", counts["R-K8S-RECONCILER"], diags)
	}
	if counts["R-K8S-STRATEGY"] != 4 {
		t.Errorf("expected 4 R-K8S-STRATEGY diagnostics (Create Status, Update Status, StatusStrategy Spec, StatusStrategy ResetObjectMetaForStatus), got %d", counts["R-K8S-STRATEGY"])
	}
	if counts["R-STDIO"] != 2 {
		t.Errorf("expected 2 R-STDIO diagnostics (fmt.Println + os.Stdout), got %d", counts["R-STDIO"])
	}
	if counts["R-SLOG"] != 3 {
		t.Errorf("expected 3 R-SLOG diagnostics (camelCase accessToken + raw secret + dangling key), got %d", counts["R-SLOG"])
	}
}

func TestTableCellsMultiErrorWrapKlogFatalAndFunctionScopedSlog(t *testing.T) {
	tmp := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module example.com/feedbacktest\n\ngo 1.23\n")

	write("pkg/klog/v2/klog.go", `package klog

func Fatalf(format string, args ...any) {}
func Exit(args ...any)                  {}
`)

	write("thirdparty/errorsx/lib.go", `package errorsx
func New(code int, reason, format string, args ...any) error { return nil }
`)
	write("pkg/errorsx/errorsx.go", `package errorsx

type ErrorX struct{}

func New(code int, reason, format string, args ...any) *ErrorX { return &ErrorX{} }
func (e *ErrorX) Error() string                                { return "" }
func (e *ErrorX) WithCause(err error) *ErrorX                  { return e }
`)

	write("pkg/metav1/table.go", `package metav1

type TableRow struct {
	Cells []interface{}
}
`)

	write("internal/apiserver/printers.go", `package apiserver

import (
	"errors"
	"fmt"
	"log/slog"

	"example.com/feedbacktest/pkg/errorsx"
 other "example.com/feedbacktest/thirdparty/errorsx"
	"example.com/feedbacktest/pkg/klog/v2"
	"example.com/feedbacktest/pkg/metav1"
)

type Phase string

var ErrBad = errors.New("bad")

func PrintTeamBad(workers int, phase Phase) metav1.TableRow {
	slog.Info("first func camel", "sessionID", "s1")
	row := metav1.TableRow{
		Cells: []interface{}{"team-a", workers, phase},
	}
	row.Cells = append(row.Cells, int32(3))
	return row
}

func PrintTeamGood(workers int, phase Phase) metav1.TableRow {
	slog.Info("second func camel", "sessionID", "s2")
	row := metav1.TableRow{
		Cells: []interface{}{"team-a", int64(workers), string(phase), true, float64(1.5), nil},
	}
	row.Cells = append(row.Cells, int64(3))
	return row
}

func CrashAndTruncateErrors(cause error) error {
	if cause == nil {
		klog.Fatalf("fatal: %v", cause)
	}
	_ = other.New(500, "Internal", "unrelated: %v", cause)
 _ = errorsx.New(500, "Internal", "failed: %v", cause)
	_ = errorsx.New(500, "Internal", "wrapped properly: %v", cause).WithCause(cause)
	_ = fmt.Errorf("%w: %w", ErrBad, cause)
	return fmt.Errorf("%w: %v", ErrBad, cause)
}
`)

	drv := golang.New()
	ctx := context.Background()
	pg, err := drv.BuildGraph(ctx, ir.BuildOptions{RootDir: tmp})
	if err != nil {
		t.Fatalf("BuildGraph: %v", err)
	}

	diags, err := drv.RunSemanticChecks(ctx, ir.SemanticCheckRequest{
		RootDir: tmp,
		Graph:   pg,
		Rules: []ir.SemanticRuleSpec{
			{ID: "R-TABLE", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.k8s-table-cells", MatchPaths: []string{"internal/**/*.go"}},
			{ID: "R-PANIC", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.no-panic", MatchPaths: []string{"internal/**/*.go"}},
			{ID: "R-WRAP", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.error-wrap", MatchPaths: []string{"internal/**/*.go"}},
			{ID: "R-SLOG", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.slog-kv", MatchPaths: []string{"internal/**/*.go"}},
		},
	})
	if err != nil {
		t.Fatalf("RunSemanticChecks: %v", err)
	}

	counts := make(map[string]int)
	slogSymbols := make(map[string]bool)
	for _, d := range diags {
		counts[d.RuleID]++
		if d.RuleID == "R-SLOG" {
			slogSymbols[d.Symbol] = true
		}
	}

	if counts["R-TABLE"] != 3 {
		t.Fatalf("expected 3 R-TABLE diagnostics (int, named Phase, int32), got %d: %+v", counts["R-TABLE"], diags)
	}
	if counts["R-PANIC"] != 1 {
		t.Fatalf("expected 1 R-PANIC diagnostic (klog.Fatalf), got %d: %+v", counts["R-PANIC"], diags)
	}
	if counts["R-WRAP"] != 2 {
		t.Fatalf("expected 2 R-WRAP diagnostics (errorsx.New without WithCause + %%w: %%v), got %d: %+v", counts["R-WRAP"], diags)
	}
	if counts["R-SLOG"] != 2 || len(slogSymbols) != 2 {
		t.Fatalf("expected 2 distinct function-scoped R-SLOG symbols, got counts=%d symbols=%v", counts["R-SLOG"], slogSymbols)
	}
}

func TestPhase2K8sAnalyzersExportedDocGeneratedHeaderReconcilerAndE2E(t *testing.T) {
	tmp := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module example.com/phase2test\n\ngo 1.24\n")

	// 1. Exported docs + fake zz_generated file without Code generated header
	write("pkg/apis/demo/types.go", `package demo

// WrongPrefix comment does not start with Widget.
type Widget struct {
	Name string
}
`)
	write("pkg/apis/demo/zz_generated.deepcopy.go", `package demo

// Hand-forged file missing standard Code generated marker!
func (w *Widget) DeepCopy() *Widget { return w }
`)
	write("pkg/apis/demo/zz_generated.defaults.go", `// Code generated by defaulter-gen. DO NOT EDIT.
package demo
`)

	// 2. Controller builder & mapper stub (simulating sigs.k8s.io/controller-runtime)
	write("sigs.k8s.io/controller-runtime/pkg/reconcile/reconcile.go", `package reconcile

type Request struct{ Name string }
`)
	write("sigs.k8s.io/controller-runtime/pkg/client/client.go", `package client

import "context"

type Object interface{}
type ListOption interface{}
type MatchingFields map[string]string

type Client interface {
	List(ctx context.Context, list any, opts ...ListOption) error
}
`)
	write("sigs.k8s.io/controller-runtime/ctrl.go", `package ctrl

import "sigs.k8s.io/controller-runtime/pkg/reconcile"

type Builder struct{}

func NewControllerManagedBy(_ any) *Builder         { return &Builder{} }
func (b *Builder) For(_ any) *Builder               { return b }
func (b *Builder) Owns(_ any) *Builder              { return b }
func (b *Builder) Watches(_ any, _ any) *Builder    { return b }
func (b *Builder) WithEventFilter(_ any) *Builder   { return b }
func (b *Builder) Complete(_ any) error             { return nil }

func EnqueueRequestsFromMapFunc(fn func(any, any) []reconcile.Request) any { return fn }
`)
	// Add replace directive so local controller-runtime stub resolves offline
	write("sigs.k8s.io/controller-runtime/go.mod", "module sigs.k8s.io/controller-runtime\n\ngo 1.24\n")
	write("go.mod", `module example.com/phase2test

go 1.24

require sigs.k8s.io/controller-runtime v0.0.0

replace sigs.k8s.io/controller-runtime => ./sigs.k8s.io/controller-runtime
`)

	write("internal/controller/bad/controller.go", `package bad

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type Parent struct{}
type ChildPod struct{}

type Reconciler struct {
	client client.Client
}

func (r *Reconciler) SetupWithManager(mgr any) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&Parent{}).
		Owns(&ChildPod{}).
		Watches(&ChildPod{}, ctrl.EnqueueRequestsFromMapFunc(r.mapPod)).
		WithEventFilter(nil).
		Complete(r)
}

func (r *Reconciler) mapPod(_ any, _ any) []reconcile.Request {
	_ = r.client.List(context.Background(), nil)
	return nil
}
`)

	// 3. E2E test with forbidden time.Sleep
	write("test/e2e/widget_e2e_test.go", `package e2e_test

import (
	"testing"
	"time"
)

func TestWidgetE2E(t *testing.T) {
	time.Sleep(2 * time.Second)
}
`)

	drv := golang.New()
	ctx := context.Background()
	pg, err := drv.BuildGraph(ctx, ir.BuildOptions{RootDir: tmp})
	if err != nil {
		t.Fatalf("BuildGraph: %v", err)
	}

	diags, err := drv.RunSemanticChecks(ctx, ir.SemanticCheckRequest{
		RootDir: tmp,
		Graph:   pg,
		Rules: []ir.SemanticRuleSpec{
			{ID: "R-DOC", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.exported-doc", MatchPaths: []string{"pkg/apis/**/*.go"}},
			{ID: "R-GEN", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.generated-header", MatchPaths: []string{"pkg/apis/**/*.go"}},
			{ID: "R-CTRL", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.k8s-reconciler", MatchPaths: []string{"internal/controller/**/*.go"}},
			{ID: "R-E2E", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.e2e-hygiene", MatchPaths: []string{"test/e2e/**/*.go"}},
		},
	})
	if err != nil {
		t.Fatalf("RunSemanticChecks: %v", err)
	}

	counts := make(map[string]int)
	for _, d := range diags {
		counts[d.RuleID]++
	}
	if counts["R-DOC"] != 2 {
		t.Fatalf("expected 2 R-DOC diagnostics (Widget type + Widget.Name field), got %d: %+v", counts["R-DOC"], diags)
	}
	if counts["R-GEN"] != 1 {
		t.Fatalf("expected 1 R-GEN diagnostic (forged zz_generated.deepcopy.go), got %d: %+v", counts["R-GEN"], diags)
	}
	if counts["R-CTRL"] != 3 {
		t.Fatalf("expected 3 R-CTRL diagnostics (duplicate Owns+Watches, global WithEventFilter, unindexed List), got %d: %+v", counts["R-CTRL"], diags)
	}
	if counts["R-E2E"] != 1 {
		t.Fatalf("expected 1 R-E2E diagnostic (time.Sleep in E2E test), got %d: %+v", counts["R-E2E"], diags)
	}
}

func TestPhase3GoAssemblyAutomaxprocsOptionsInitAndInterfaceAssertion(t *testing.T) {
	tmp := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("go.uber.org/automaxprocs/automaxprocs.go", "package automaxprocs\n")
	write("go.uber.org/automaxprocs/maxprocs/maxprocs.go", "package maxprocs\n")
	write("go.uber.org/automaxprocs/go.mod", "module go.uber.org/automaxprocs\n\ngo 1.24\n")
	write("go.mod", `module example.com/phase3test

go 1.24

require go.uber.org/automaxprocs v0.0.0

replace go.uber.org/automaxprocs => ./go.uber.org/automaxprocs
`)

	// 1. Bad main.go blank-importing automaxprocs/maxprocs subpackage
	write("cmd/badbin/main.go", `package main

import _ "go.uber.org/automaxprocs/maxprocs"

func main() {}
`)
	// Good main.go blank-importing root automaxprocs
	write("cmd/goodbin/main.go", `package main

import _ "go.uber.org/automaxprocs"

func main() {}
`)

	// 2. Options spawning goroutine and opening listener during resource-free phase
	write("cmd/badbin/app/options/options.go", `package options

import "net"

type ServerOptions struct{}

func (o *ServerOptions) Complete() error {
	go func() {}()
	_, _ = net.Listen("tcp", "127.0.0.1:0")
	return nil
}
`)

	// 3. Bad adapter using func init() and missing var _ Port = (*Adapter)(nil)
	write("internal/channel/adapter/bad/adapter.go", `package bad

func init() {}

type Adapter struct{}
`)

	// 4. Good multi-file single-package adapter with var _ Port = (*Adapter)(nil) in factory.go
	write("internal/channel/adapter/good/protocol.go", `package good

type Frame struct{ ID string }
`)
	write("internal/channel/adapter/good/factory.go", `package good

type Port interface{ Kind() string }

type Adapter struct{}

var _ Port = (*Adapter)(nil)

func (Adapter) Kind() string { return "good" }
`)

	drv := golang.New()
	ctx := context.Background()
	pg, err := drv.BuildGraph(ctx, ir.BuildOptions{RootDir: tmp})
	if err != nil {
		t.Fatalf("BuildGraph: %v", err)
	}

	diags, err := drv.RunSemanticChecks(ctx, ir.SemanticCheckRequest{
		RootDir: tmp,
		Graph:   pg,
		Rules: []ir.SemanticRuleSpec{
			{ID: "R-MAXPROCS", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.automaxprocs-import", MatchPaths: []string{"cmd/**/*.go"}},
			{ID: "R-OPTS", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.options-hygiene", MatchPaths: []string{"cmd/**/options/**/*.go"}},
			{ID: "R-NOINIT", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.no-init-func", MatchPaths: []string{"internal/**/adapter/**/*.go"}},
			{ID: "R-IFACE", Severity: report.SeverityError, Phase: report.PhasePerEdit, Analyzer: "go.interface-assertion", MatchPaths: []string{"internal/**/adapter/**/*.go"}},
		},
	})
	if err != nil {
		t.Fatalf("RunSemanticChecks: %v", err)
	}

	counts := make(map[string]int)
	for _, d := range diags {
		if strings.Contains(d.Path, "goodbin") || strings.Contains(d.Path, "adapter/good") {
			t.Fatalf("unexpected false positive in clean package %s:%d: [%s] %s", d.Path, d.Line, d.RuleID, d.Message)
		}
		counts[d.RuleID]++
	}
	if counts["R-MAXPROCS"] != 1 {
		t.Fatalf("expected 1 R-MAXPROCS diagnostic, got %d: %+v", counts["R-MAXPROCS"], diags)
	}
	if counts["R-OPTS"] != 2 {
		t.Fatalf("expected 2 R-OPTS diagnostics (goroutine + net.Listen), got %d: %+v", counts["R-OPTS"], diags)
	}
	if counts["R-NOINIT"] != 1 {
		t.Fatalf("expected 1 R-NOINIT diagnostic, got %d: %+v", counts["R-NOINIT"], diags)
	}
	if counts["R-IFACE"] != 1 {
		t.Fatalf("expected 1 R-IFACE diagnostic on adapter/bad (and 0 on multi-file adapter/good), got %d: %+v", counts["R-IFACE"], diags)
	}
}

func TestGolangDriverLeanTrustedAnalyzer(t *testing.T) {
	supported := false
	for _, a := range golang.SupportedAnalyzers() {
		if a == "go.lean-trusted" {
			supported = true
			break
		}
	}
	if !supported {
		t.Fatalf("expected go.lean-trusted in golang.SupportedAnalyzers()")
	}

	tmp := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module example.com/leantest\n\ngo 1.24\n")
	write("internal/policy/domain/eval.go", `package domain

//lean:requires x >= 0
//lean:ensures res >= 0
func SafeAdd(x int) int { return x }

//lean:trusted
func TrustedA(x int) int { return x }

//nolint:all
//lean:trusted legacy fast-path
func TrustedB(x int) int {
	_ = "//lean:trusted inside string literal"
	return x
}
`)
	write("internal/policy/domain/eval_test.go", `package domain

import "testing"

//lean:trusted helper in test
func TestEval(t *testing.T) {
	_ = "//lean:trusted in test string"
	_ = SafeAdd(1)
}
`)
	write("internal/policy/adapter/http.go", `package adapter

//lean:trusted outside formal ring must be ignored
func Serve() {}
`)

	arch := &compiler.ArchitectureMap{
		Spec: compiler.ArchitectureSpec{
			Components: []compiler.ComponentSpec{
				{
					Name: "policy",
					Root: "internal/policy",
					Rings: map[string]compiler.RingSpec{
						"domain": {
							Paths:  []string{"internal/policy/domain"},
							Purity: "stdlib-only",
							Formal: &compiler.FormalSpec{Engine: compiler.FormalEngineGo2Lean},
						},
						"adapter": {
							Paths:  []string{"internal/policy/adapter"},
							Purity: "unrestricted",
						},
					},
				},
			},
		},
	}

	drv := golang.New()
	ctx := context.Background()
	pg, err := drv.BuildGraph(ctx, ir.BuildOptions{RootDir: tmp})
	if err != nil {
		t.Fatalf("BuildGraph: %v", err)
	}

	// Ensure _test.go imports did NOT leak into pg.Edges when includeTests=false
	for _, e := range pg.Edges {
		if strings.HasSuffix(e.File, "_test.go") {
			t.Fatalf("unexpected edge from _test.go when includeTests=false: %+v", e)
		}
	}

	rule := ir.SemanticRuleSpec{
		ID:       compiler.RuleFormalLeanTrusted,
		Severity: report.SeverityError,
		Phase:    report.PhasePerEdit,
		Analyzer: "go.lean-trusted",
		Params: map[string]any{
			"architecture": arch,
			"engine":       compiler.FormalEngineGo2Lean,
		},
	}

	diags, err := drv.RunSemanticChecks(ctx, ir.SemanticCheckRequest{
		RootDir: tmp,
		Graph:   pg,
		Rules:   []ir.SemanticRuleSpec{rule},
	})
	if err != nil {
		t.Fatalf("RunSemanticChecks: %v", err)
	}
	if len(diags) != 3 {
		t.Fatalf("expected 3 INV-FORMAL-LEAN-TRUSTED diagnostics (2 in eval.go + 1 in eval_test.go), got %d: %+v", len(diags), diags)
	}
	seenFP := make(map[string]bool)
	for i := range diags {
		diags[i].EnsureFingerprint()
		if diags[i].RuleID != compiler.RuleFormalLeanTrusted {
			t.Fatalf("unexpected ruleID: %+v", diags[i])
		}
		if strings.Contains(diags[i].Path, "adapter") {
			t.Fatalf("unexpected diagnostic outside formal ring: %+v", diags[i])
		}
		if seenFP[diags[i].Fingerprint] {
			t.Fatalf("expected distinct fingerprints across trusted sites, got duplicate on %+v", diags[i])
		}
		seenFP[diags[i].Fingerprint] = true
	}

	// Single-file TargetFiles filter works for eval.go alone
	diagsSingle, err := drv.RunSemanticChecks(ctx, ir.SemanticCheckRequest{
		RootDir:     tmp,
		Graph:       pg,
		TargetFiles: []string{"internal/policy/domain/eval.go"},
		Rules:       []ir.SemanticRuleSpec{rule},
	})
	if err != nil {
		t.Fatalf("RunSemanticChecks single file: %v", err)
	}
	if len(diagsSingle) != 2 {
		t.Fatalf("expected 2 diagnostics for eval.go alone, got %d: %+v", len(diagsSingle), diagsSingle)
	}
}
