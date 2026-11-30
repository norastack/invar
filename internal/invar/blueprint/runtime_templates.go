package blueprint

import (
	"fmt"
	"path"
	"strings"

	"github.com/LiangNing7/invar/internal/invar/tpl"
)

const (
	defaultCobraVersion             = "v1.10.2"
	defaultMousetrapVersion         = "v1.1.0"
	defaultPflagVersion             = "v1.0.9"
	defaultGinVersion               = "v1.11.0"
	defaultEchoVersion              = "v4.13.4"
	defaultGRPCVersion              = "v1.84.0"
	defaultProtobufVersion          = "v1.36.12"
	defaultKratosVersion            = "v2.9.2"
	defaultGenprotoAPIVersion       = "v0.0.0-20260928230214-8a89bd6388cc"
	defaultK8sAPIMachineryVersion   = "v0.37.0"
	defaultK8sClientGoVersion       = "v0.37.0"
	defaultControllerRuntimeVersion = "v0.25.1"
)

func hasCLIToolService(bp *Blueprint) bool {
	for _, s := range bp.Spec.Services {
		if s.Archetype == ArchetypeCLITool {
			return true
		}
	}
	return false
}

func hasGinService(bp *Blueprint) bool {
	for _, s := range bp.Spec.Services {
		if s.Archetype == ArchetypeWebServer && s.Transport == TransportGin {
			return true
		}
	}
	return false
}

func hasEchoService(bp *Blueprint) bool {
	for _, s := range bp.Spec.Services {
		if s.Archetype == ArchetypeWebServer && s.Transport == TransportEcho {
			return true
		}
	}
	return false
}

func hasGRPCService(bp *Blueprint) bool {
	for _, s := range bp.Spec.Services {
		if s.Archetype == ArchetypeWebServer && s.Transport == TransportGRPC {
			return true
		}
	}
	return false
}

func hasKratosService(bp *Blueprint) bool {
	for _, s := range bp.Spec.Services {
		if s.Archetype == ArchetypeWebServer && s.Transport == TransportKratos {
			return true
		}
	}
	return false
}

func hasProtoService(bp *Blueprint) bool {
	return hasGRPCService(bp) || hasKratosService(bp)
}

func hasControllerRuntimeService(bp *Blueprint) bool {
	for _, s := range bp.Spec.Services {
		if (s.Archetype == ArchetypeControllerManager || s.Archetype == ArchetypeOperator) && s.Runtime == RuntimeControllerRuntime {
			return true
		}
	}
	return false
}

func renderGoMod(bp *Blueprint) string {
	goVer := "1.24"
	var reqs []string
	seen := make(map[string]bool)
	addReq := func(line string) {
		if !seen[line] {
			seen[line] = true
			reqs = append(reqs, line)
		}
	}
	if hasCLIToolService(bp) {
		addReq("\tgithub.com/spf13/cobra " + defaultCobraVersion)
		addReq("\tgithub.com/inconshreveable/mousetrap " + defaultMousetrapVersion + " // indirect")
		addReq("\tgithub.com/spf13/pflag " + defaultPflagVersion + " // indirect")
	}
	if hasGinService(bp) {
		goVer = "1.25.0"
		addReq("\tgithub.com/gin-gonic/gin " + defaultGinVersion)
	}
	if hasEchoService(bp) {
		goVer = "1.25.0"
		addReq("\tgithub.com/labstack/echo/v4 " + defaultEchoVersion)
	}
	if hasKratosService(bp) {
		goVer = "1.25.0"
		addReq("\tgithub.com/go-kratos/kratos/v2 " + defaultKratosVersion)
		addReq("\tgoogle.golang.org/genproto/googleapis/api " + defaultGenprotoAPIVersion)
		addReq("\tgoogle.golang.org/grpc " + defaultGRPCVersion)
		addReq("\tgoogle.golang.org/protobuf " + defaultProtobufVersion)
	}
	if hasGRPCService(bp) {
		goVer = "1.25.0"
		addReq("\tgoogle.golang.org/grpc " + defaultGRPCVersion)
		addReq("\tgoogle.golang.org/protobuf " + defaultProtobufVersion)
	}
	if hasControllerRuntimeService(bp) {
		goVer = "1.26.0"
		addReq("\tk8s.io/apimachinery " + defaultK8sAPIMachineryVersion)
		addReq("\tk8s.io/client-go " + defaultK8sClientGoVersion)
		addReq("\tsigs.k8s.io/controller-runtime " + defaultControllerRuntimeVersion)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "module %s\n\ngo %s\n", bp.Metadata.ModulePath, goVer)
	if len(reqs) > 0 {
		b.WriteString("\nrequire (\n")
		for _, r := range reqs {
			b.WriteString(r)
			b.WriteByte('\n')
		}
		b.WriteString(")\n")
	}
	return b.String()
}

func renderGoSum(bp *Blueprint) string {
	if !hasCLIToolService(bp) {
		return ""
	}
	return strings.Join([]string{
		"github.com/inconshreveable/mousetrap v1.1.0 h1:wN+x4NVGpMsO7ErUn/mUI3vEoE6Jt13X2s0bqwp9tc8=",
		"github.com/inconshreveable/mousetrap v1.1.0/go.mod h1:vpF70FUmC8bwa3OWnCshd2FqLfsEA9PFc4w1p2J65bw=",
		"github.com/spf13/cobra v1.10.2 h1:DMTTonx5m65Ic0GOoRY2c16WCbHxOOw6xxezuLaBpcU=",
		"github.com/spf13/cobra v1.10.2/go.mod h1:7C1pvHqHw5A4vrJfjNwvOdzYu0Gml16OCs2GRiTUUS4=",
		"github.com/spf13/pflag v1.0.9 h1:9exaQaMOCwffKiiiYk6/BndUBv+iRViNW+4lEMi0PvY=",
		"github.com/spf13/pflag v1.0.9/go.mod h1:McXfInJRrz4CZXVZOBLb0bTZqETkiAhM9Iw0y3An2Bg=",
		"",
	}, "\n")
}

func renderWebFrameworkMainGo(modPath string, svc ServiceSpec, framework string) string {
	r := strings.NewReplacer(
		"__MOD__", modPath,
		"__SVC_ROOT__", "internal/"+svc.Name,
		"__BIN__", svc.BinaryName,
		"__FW__", framework,
	)
	return r.Replace(`package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"__MOD__/__SVC_ROOT__/server"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	srv := server.New(server.Config{Addr: addr})
	slog.Info("starting __FW__ server", "binary", "__BIN__", "addr", addr)
	if err := srv.ListenAndServe(ctx); err != nil {
		slog.Error("__FW__ server exited", "binary", "__BIN__", "error", err)
		os.Exit(1)
	}
}
`)
}

func renderMQRuntimeMainGo(modPath string, svc ServiceSpec) string {
	r := strings.NewReplacer(
		"__MOD__", modPath,
		"__SVC_ROOT__", "internal/"+svc.Name,
		"__BIN__", svc.BinaryName,
	)
	return r.Replace(`package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	mqrt "__MOD__/__SVC_ROOT__/runtime"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	broker := mqrt.NewBroker()
	idem := mqrt.NewMemoryIdempotencyStore()
	dlq := mqrt.NewMemoryDeadLetterSink()
	eng, err := mqrt.NewEngine(broker, idem, dlq)
	if err != nil {
		slog.Error("init mqserver engine failed", "binary", "__BIN__", "error", err)
		os.Exit(1)
	}
	slog.Info("starting mqserver", "binary", "__BIN__", "topics", eng.KnownTopics())
	if err := eng.Run(ctx, 250*time.Millisecond); err != nil {
		slog.Error("mqserver exited", "binary", "__BIN__", "error", err)
		os.Exit(1)
	}
}
`)
}

func renderJobRuntimeMainGo(modPath string, svc ServiceSpec) string {
	r := strings.NewReplacer(
		"__MOD__", modPath,
		"__SVC_ROOT__", "internal/"+svc.Name,
		"__BIN__", svc.BinaryName,
	)
	return r.Replace(`package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	jobrt "__MOD__/__SVC_ROOT__/runtime"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runner, err := jobrt.NewRunner(jobrt.RunnerConfig{PollInterval: time.Second})
	if err != nil {
		slog.Error("init jobserver runner failed", "binary", "__BIN__", "error", err)
		os.Exit(1)
	}
	slog.Info("starting jobserver", "binary", "__BIN__", "watchers", runner.KnownWatchers())
	if err := runner.Run(ctx); err != nil {
		slog.Error("jobserver exited", "binary", "__BIN__", "error", err)
		os.Exit(1)
	}
}
`)
}

func renderKratosMainGo(modPath string, svc ServiceSpec) string {
	r := strings.NewReplacer(
		"__MOD__", modPath,
		"__SVC_ROOT__", "internal/"+svc.Name,
		"__SVC_NAME__", svc.Name,
		"__BIN__", svc.BinaryName,
	)
	return r.Replace(`package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"__MOD__/__SVC_ROOT__/server"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	httpAddr := os.Getenv("HTTP_ADDR")
	if httpAddr == "" {
		httpAddr = "127.0.0.1:8080"
	}
	grpcAddr := os.Getenv("GRPC_ADDR")
	if grpcAddr == "" {
		grpcAddr = "127.0.0.1:9090"
	}

	bundle, err := server.New(ctx, server.Config{
		ServiceID:   "__BIN__",
		ServiceName: "__SVC_NAME__",
		Version:     "v0.1.0",
		HTTPAddr:    httpAddr,
		GRPCAddr:    grpcAddr,
	})
	if err != nil {
		slog.Error("init kratos server failed", "binary", "__BIN__", "error", err)
		os.Exit(1)
	}

	slog.Info("starting kratos server", "binary", "__BIN__", "http_addr", httpAddr, "grpc_addr", grpcAddr)
	if err := bundle.Run(); err != nil {
		slog.Error("kratos server exited", "binary", "__BIN__", "error", err)
		os.Exit(1)
	}
}
`)
}

func renderGRPCMainGo(modPath string, svc ServiceSpec) string {
	r := strings.NewReplacer(
		"__MOD__", modPath,
		"__SVC_ROOT__", "internal/"+svc.Name,
		"__BIN__", svc.BinaryName,
	)
	return r.Replace(`package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"__MOD__/__SVC_ROOT__/server"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	addr := os.Getenv("GRPC_ADDR")
	if addr == "" {
		addr = "127.0.0.1:9090"
	}
	srv := server.New(server.Config{Addr: addr})
	slog.Info("starting grpc server", "binary", "__BIN__", "addr", addr)
	if err := srv.ListenAndServe(ctx); err != nil {
		slog.Error("grpc server exited", "binary", "__BIN__", "error", err)
		os.Exit(1)
	}
}
`)
}

func renderControllerRuntimeMainGo(modPath string, svc ServiceSpec) string {
	r := strings.NewReplacer(
		"__MOD__", modPath,
		"__BIN__", svc.BinaryName,
	)
	return r.Replace(`package main

import (
	"log/slog"
	"os"

	ctrl "sigs.k8s.io/controller-runtime"

	"__MOD__/cmd/__BIN__/app"
)

func main() {
	ctx := ctrl.SetupSignalHandler()
	cfg := app.Config{
		MetricsAddr: os.Getenv("METRICS_ADDR"),
		ProbeAddr:   os.Getenv("PROBE_ADDR"),
		LeaderElect: os.Getenv("LEADER_ELECT") == "true",
	}
	if err := app.Run(ctx, cfg); err != nil {
		slog.Error("controller manager exited", "binary", "__BIN__", "error", err)
		os.Exit(1)
	}
}
`)
}

func buildControllerRuntimeAppFiles(modPath string, svc ServiceSpec) map[string]string {
	appDir := path.Join("cmd", svc.BinaryName, "app")
	grpLower := tpl.ToFlatLower(svc.Groups[0])
	kindPascal := tpl.ToPascal(svc.StarterKind)
	kindKebab := tpl.ToKebab(svc.StarterKind)

	controllerNameSuffix := "-controller"
	if svc.Archetype == ArchetypeOperator {
		controllerNameSuffix = "-operator"
	}
	starterCtrlName := kindKebab + controllerNameSuffix

	r := strings.NewReplacer(
		"__MOD__", modPath,
		"__BIN__", svc.BinaryName,
		"__GRP__", grpLower,
		"__VER__", svc.APIVersion,
		"__API_ALIAS__", grpLower+svc.APIVersion,
		"__KIND__", kindPascal,
		"__STARTER_CTRL__", starterCtrlName,
	)

	files := make(map[string]string)

	files[path.Join(appDir, "manager.go")] = r.Replace(`package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/go-logr/logr"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

// Config parameterizes the controller-runtime Manager runtime.
type Config struct {
	MetricsAddr string
	ProbeAddr   string
	LeaderElect bool
	RESTConfig  *rest.Config
}

// NewManager builds a configured controller-runtime Manager with Scheme, probes, and controllers wired.
func NewManager(ctx context.Context, cfg Config) (ctrl.Manager, error) {
	scheme, err := BuildScheme()
	if err != nil {
		return nil, fmt.Errorf("build scheme: %w", err)
	}
	restCfg := cfg.RESTConfig
	if restCfg == nil {
		restCfg, err = ctrl.GetConfig()
		if err != nil {
			return nil, fmt.Errorf("load kubeconfig: %w", err)
		}
	}
	metricsAddr := cfg.MetricsAddr
	if metricsAddr == "" {
		metricsAddr = "0"
	}
	probeAddr := cfg.ProbeAddr
	if probeAddr == "" {
		probeAddr = ":8081"
	}
	mgr, err := ctrl.NewManager(restCfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: metricsAddr},
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         cfg.LeaderElect,
		LeaderElectionID:       "__BIN__.invar.dev",
	})
	if err != nil {
		return nil, fmt.Errorf("create controller manager: %w", err)
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return nil, fmt.Errorf("add healthz check: %w", err)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return nil, fmt.Errorf("add readyz check: %w", err)
	}
	recoverPanic := true
	if err := SetupControllers(ctx, mgr, controller.Options{
		MaxConcurrentReconciles: 1,
		RecoverPanic:            &recoverPanic,
	}); err != nil {
		return nil, err
	}
	return mgr, nil
}

// Run constructs and starts the Manager until ctx is cancelled.
func Run(ctx context.Context, cfg Config) error {
	ctrl.SetLogger(logr.FromSlogHandler(slog.Default().Handler()))
	mgr, err := NewManager(ctx, cfg)
	if err != nil {
		return err
	}
	slog.Info("starting controller manager", "binary", "__BIN__", "controllers", KnownControllers())
	if err := mgr.Start(ctx); err != nil {
		return fmt.Errorf("run controller manager: %w", err)
	}
	return nil
}
`)

	files[path.Join(appDir, "scheme.go")] = `package app

import (
	"fmt"

	"k8s.io/apimachinery/pkg/runtime"
	// +invar:wiring:begin scheme-imports
	// +invar:wiring:end scheme-imports
)

// BuildScheme constructs a runtime.Scheme with all watched API groups registered.
func BuildScheme() (*runtime.Scheme, error) {
	scheme := runtime.NewScheme()
	// +invar:wiring:begin scheme-register
	// +invar:wiring:end scheme-register
	return scheme, nil
}
`

	files[path.Join(appDir, "controllers.go")] = `package app

import (
	"context"
	"fmt"
	"sort"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	// +invar:wiring:begin controller-imports
	// +invar:wiring:end controller-imports
)

// ControllerDescriptor registers one controller's canonical name, Manager wiring, and reconciler factory.
type ControllerDescriptor struct {
	Name              string
	SetupWithManager  func(ctx context.Context, mgr ctrl.Manager, opts controller.Options) error
	NewReconcilerFunc func(cl client.Client) reconcile.Reconciler
}

// NewControllerDescriptors returns all controllers wired into this binary.
func NewControllerDescriptors() []ControllerDescriptor {
	return []ControllerDescriptor{
		// +invar:wiring:begin controller-descriptors
		// +invar:wiring:end controller-descriptors
	}
}

// KnownControllers returns sorted canonical controller names.
func KnownControllers() []string {
	descs := NewControllerDescriptors()
	names := make([]string, 0, len(descs))
	for _, d := range descs {
		names = append(names, d.Name)
	}
	sort.Strings(names)
	return names
}

// SetupControllers binds all registered controllers onto mgr.
func SetupControllers(ctx context.Context, mgr ctrl.Manager, opts controller.Options) error {
	for _, desc := range NewControllerDescriptors() {
		if err := desc.SetupWithManager(ctx, mgr, opts); err != nil {
			return fmt.Errorf("setup controller %q: %w", desc.Name, err)
		}
	}
	return nil
}
`

	files[path.Join(appDir, "manager_wiring_test.go")] = r.Replace(`package app_test

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"__MOD__/cmd/__BIN__/app"
	__API_ALIAS__ "__MOD__/pkg/apis/__GRP__/__VER__"
)

func TestManagerSchemeAndStarterControllerWiring(t *testing.T) {
	ctx := context.Background()
	scheme, err := app.BuildScheme()
	if err != nil {
		t.Fatalf("BuildScheme failed: %v", err)
	}

	starter := &__API_ALIAS__.__KIND__{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:  "default",
			Name:       "smoke-item",
			Generation: 2,
		},
		Spec: __API_ALIAS__.__KIND__Spec{
			Replicas: 1,
		},
	}

	gvk, _, err := scheme.ObjectKinds(starter)
	if err != nil || len(gvk) == 0 {
		t.Fatalf("expected starter Kind registered in scheme, got gvk=%v err=%v", gvk, err)
	}

	descs := app.NewControllerDescriptors()
	var target *app.ControllerDescriptor
	for i := range descs {
		if descs[i].Name == "__STARTER_CTRL__" {
			target = &descs[i]
			break
		}
	}
	if target == nil {
		t.Fatalf("expected controller %q in NewControllerDescriptors(), got %v", "__STARTER_CTRL__", app.KnownControllers())
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(starter).
		WithObjects(starter).
		Build()

	rec := target.NewReconcilerFunc(cl)
	key := types.NamespacedName{Namespace: "default", Name: "smoke-item"}

	// Drive two reconcile turns (finalizer attach + status patch).
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile turn 1 failed: %v", err)
	}
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile turn 2 failed: %v", err)
	}

	var got __API_ALIAS__.__KIND__
	if err := cl.Get(ctx, key, &got); err != nil {
		t.Fatalf("get reconciled object failed: %v", err)
	}
	if got.Status.ObservedGeneration != 2 || got.Status.Phase != "Ready" {
		t.Fatalf("expected Ready status with ObservedGeneration=2, got %+v", got.Status)
	}
}
`)

	files[path.Join(appDir, "envtest_test.go")] = r.Replace(`package app_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"__MOD__/cmd/__BIN__/app"
	__API_ALIAS__ "__MOD__/pkg/apis/__GRP__/__VER__"
)

func TestManagerEnvtestLiveReconciliation(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set; install envtest assets via setup-envtest to run live kube-apiserver reconciliation")
	}

	testEnv := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "..", "manifests", "crd")},
		ErrorIfCRDPathMissing: false,
	}
	cfg, err := testEnv.Start()
	if err != nil {
		t.Fatalf("start envtest: %v", err)
	}
	t.Cleanup(func() { _ = testEnv.Stop() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	mgr, err := app.NewManager(ctx, app.Config{
		MetricsAddr: "0",
		ProbeAddr:   "0",
		RESTConfig:  cfg,
	})
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- mgr.Start(ctx)
	}()

	if !mgr.GetCache().WaitForCacheSync(ctx) {
		t.Fatal("manager informer cache failed to sync")
	}

	cl := mgr.GetClient()
	obj := &__API_ALIAS__.__KIND__{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "default",
			Name:      "envtest-item",
		},
		Spec: __API_ALIAS__.__KIND__Spec{Replicas: 1},
	}
	if err := cl.Create(ctx, obj); err != nil {
		t.Fatalf("create CR in envtest: %v", err)
	}

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	key := types.NamespacedName{Namespace: "default", Name: "envtest-item"}
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s status convergence", key.String())
		case mgrErr := <-errCh:
			if mgrErr != nil {
				t.Fatalf("manager exited unexpectedly: %v", mgrErr)
			}
		case <-ticker.C:
			var got __API_ALIAS__.__KIND__
			if err := cl.Get(ctx, key, &got); err == nil && got.Status.Phase == "Ready" && got.Status.ObservedGeneration == got.Generation {
				cancel()
				return
			}
		}
	}
}
`)

	return files
}

func buildStandaloneControllerAPIFiles(svc ServiceSpec) map[string]string {
	grpLower := tpl.ToFlatLower(svc.Groups[0])
	kindPascal := tpl.ToPascal(svc.StarterKind)
	kindSnake := tpl.ToSnake(svc.StarterKind)
	kindPlural := tpl.ToPlural(tpl.ToFlatLower(svc.StarterKind))
	apiDir := path.Join("pkg", "apis", grpLower, svc.APIVersion)

	r := strings.NewReplacer(
		"__GRP__", grpLower,
		"__DOMAIN__", svc.Domain,
		"__VER__", svc.APIVersion,
		"__BIN__", svc.BinaryName,
		"__KIND__", kindPascal,
		"__PLURAL__", kindPlural,
	)

	files := make(map[string]string)
	files[path.Join(apiDir, "doc.go")] = r.Replace(`// +k8s:deepcopy-gen=package
// +groupName=__GRP__.__DOMAIN__

// Package __VER__ contains API types watched by __BIN__.
package __VER__
`)

	files[path.Join(apiDir, "register.go")] = r.Replace(`package __VER__

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// GroupName is the watched API group name.
const GroupName = "__GRP__.__DOMAIN__"

// Version is the watched API version.
const Version = "__VER__"

// SchemeGroupVersion identifies this group and version inside a runtime.Scheme.
var SchemeGroupVersion = schema.GroupVersion{Group: GroupName, Version: Version}

// SchemeBuilder registers all types in this group/version into a runtime.Scheme.
var SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

// AddToScheme installs this group/version into scheme.
var AddToScheme = SchemeBuilder.AddToScheme

func addKnownTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(SchemeGroupVersion,
		// +invar:wiring:begin known-types
		&__KIND__{},
		&__KIND__List{},
		// +invar:wiring:end known-types
	)
	metav1.AddToGroupVersion(scheme, SchemeGroupVersion)
	return nil
}
`)

	files[path.Join(apiDir, kindSnake+"_types.go")] = r.Replace(`package __VER__

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// __KIND__ is the watched API resource for __PLURAL__.
type __KIND__ struct {
	metav1.TypeMeta   ` + "`json:\",inline\"`" + `
	metav1.ObjectMeta ` + "`json:\"metadata,omitempty\"`" + `

	Spec   __KIND__Spec   ` + "`json:\"spec,omitempty\"`" + `
	Status __KIND__Status ` + "`json:\"status,omitempty\"`" + `
}

// __KIND__Spec defines desired state for __KIND__.
type __KIND__Spec struct {
	Replicas     int32  ` + "`json:\"replicas,omitempty\"`" + `
	Suspend      bool   ` + "`json:\"suspend,omitempty\"`" + `
	ProviderType string ` + "`json:\"providerType,omitempty\"`" + `
	SecretName   string ` + "`json:\"secretName,omitempty\"`" + `
	Image        string ` + "`json:\"image,omitempty\"`" + `
}

// __KIND__Status defines observed state for __KIND__.
type __KIND__Status struct {
	ObservedGeneration int64  ` + "`json:\"observedGeneration,omitempty\"`" + `
	Phase              string ` + "`json:\"phase,omitempty\"`" + `
	ReadyReplicas      int32  ` + "`json:\"readyReplicas,omitempty\"`" + `
	Reason             string ` + "`json:\"reason,omitempty\"`" + `
	Message            string ` + "`json:\"message,omitempty\"`" + `
}

// +kubebuilder:object:root=true
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// __KIND__List contains a list of __KIND__.
type __KIND__List struct {
	metav1.TypeMeta ` + "`json:\",inline\"`" + `
	metav1.ListMeta ` + "`json:\"metadata,omitempty\"`" + `
	Items           []__KIND__ ` + "`json:\"items\"`" + `
}

var (
	_ runtime.Object = (*__KIND__)(nil)
	_ runtime.Object = (*__KIND__List)(nil)
)

// DeepCopyInto copies the receiver into out.
func (in *__KIND__) DeepCopyInto(out *__KIND__) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	out.Spec = in.Spec
	out.Status = in.Status
}

// DeepCopy creates a deep copy of __KIND__.
func (in *__KIND__) DeepCopy() *__KIND__ {
	if in == nil {
		return nil
	}
	out := new(__KIND__)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *__KIND__) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

// DeepCopyInto copies the receiver list into out.
func (in *__KIND__List) DeepCopyInto(out *__KIND__List) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]__KIND__, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

// DeepCopy creates a deep copy of __KIND__List.
func (in *__KIND__List) DeepCopy() *__KIND__List {
	if in == nil {
		return nil
	}
	out := new(__KIND__List)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *__KIND__List) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
`)

	return files
}
