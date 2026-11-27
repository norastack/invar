package blueprint

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/fsx"
	"github.com/LiangNing7/invar/internal/invar/pack"
	"github.com/LiangNing7/invar/internal/invar/tpl"
)

const DefaultBlueprintRelPath = ".invar/blueprint.yaml"

// Init writes a starter `.invar/blueprint.yaml` into workDir.
func Init(workDir, projectName, modulePath string, force, dryRun bool) ([]fsx.FileOp, error) {
	wsFS, err := fsx.NewOsFS(workDir)
	if err != nil {
		return nil, err
	}
	if modulePath == "" {
		modulePath = detectModulePath(wsFS, "example.com/"+nonEmpty(projectName, "platform"))
	}
	if projectName == "" {
		parts := strings.Split(modulePath, "/")
		projectName = parts[len(parts)-1]
	}

	starter := fmt.Sprintf(`apiVersion: invar.dev/v1alpha1
kind: Blueprint
metadata:
  name: %s
  modulePath: %s
  shortDescription: "%s multi-service platform"
  image:
    registryPrefix: ghcr.io/example
    dockerfileMode: multi-stage
    distrolessMode: auto
  deploymentMethod: kubernetes
  makefileMode: structured
spec:
  services:
    - name: apiserver
      binaryName: %s-webserver
      archetype: webserver
      starterKind: Item
    - name: controller
      binaryName: %s-controller-manager
      archetype: controller-manager
      domain: %s.io
      groups: [core]
      starterKind: Workload
`, projectName, modulePath, projectName, projectName, projectName, tpl.ToFlatLower(projectName))

	fm := fsx.NewFileManager(wsFS, force, dryRun)
	if _, err := fm.WriteManaged(DefaultBlueprintRelPath, []byte(starter), false); err != nil {
		return nil, err
	}
	return fm.Ops(), nil
}

// Apply reads a Blueprint manifest, scaffolds missing service binaries/build/deploy artifacts,
// delegates starter slices to built-in PatternPacks, and synchronizes `.invar/architecture.yaml`.
func Apply(workDir, blueprintRelPath string, force, dryRun bool) (*ApplyResult, error) {
	if strings.TrimSpace(blueprintRelPath) == "" {
		blueprintRelPath = DefaultBlueprintRelPath
	}
	wsFS, err := fsx.NewOsFS(workDir)
	if err != nil {
		return nil, err
	}
	rawBP, err := wsFS.ReadFile(blueprintRelPath)
	if err != nil {
		return nil, fmt.Errorf("read blueprint %s: %w", blueprintRelPath, err)
	}
	var bp Blueprint
	if err := compiler.DecodeStrictYAML(blueprintRelPath, rawBP, &bp); err != nil {
		return nil, err
	}
	if err := validateBlueprint(&bp, blueprintRelPath); err != nil {
		return nil, err
	}

	fm := fsx.NewFileManager(wsFS, force, dryRun)
	var created, skipped, appliedSvcs []string
	recordOp := func(rel string, op fsx.OpKind) {
		switch op {
		case fsx.OpCreated, fsx.OpUpdated:
			created = append(created, rel)
		case fsx.OpSkipped, fsx.OpUnchanged:
			skipped = append(skipped, rel)
		}
	}

	// 1. Ensure go.mod exists
	goModContent := renderGoMod(&bp)
	if op, err := fm.WriteManaged("go.mod", []byte(goModContent), true); err != nil {
		return nil, err
	} else {
		recordOp("go.mod", op)
	}

	// 2. Scaffold per-service starter slices via PatternPacks + binary entrypoints
	_, packCatalog, err := pack.ResolveCatalog(workDir)
	if err != nil {
		return nil, err
	}

	for _, svc := range bp.Spec.Services {
		appliedSvcs = append(appliedSvcs, fmt.Sprintf("%s (%s)", svc.BinaryName, svc.Archetype))
		packName, packParams, extraFiles, mainSrc, cfgSrc, err := buildServicePlan(bp.Metadata.ModulePath, svc)
		if err != nil {
			return nil, err
		}

		// Write service plumbing files first so PatternPack wiringPatches can patch their anchors cleanly.
		if len(extraFiles) > 0 {
			extraKeys := make([]string, 0, len(extraFiles))
			for k := range extraFiles {
				extraKeys = append(extraKeys, k)
			}
			sort.Strings(extraKeys)
			for _, rel := range extraKeys {
				op, err := fm.WriteManaged(rel, []byte(extraFiles[rel]), true)
				if err != nil {
					return nil, err
				}
				recordOp(rel, op)
			}
		}

		// Render PatternPack starter slice + wiringPatches via fm so dryRun & skipIfExists stay atomic
		if packName != "" {
			entry, ok := packCatalog[packName]
			if !ok {
				return nil, fmt.Errorf("required built-in PatternPack %q not found", packName)
			}
			variant, err := entry.Pack.Spec.Scaffold.ResolveVariant("")
			if err != nil {
				return nil, fmt.Errorf("service %s (%s): %w", svc.Name, packName, err)
			}
			action, err := entry.Pack.Spec.Scaffold.ResolveAction("")
			if err != nil {
				return nil, fmt.Errorf("service %s (%s): %w", svc.Name, packName, err)
			}
			resolved, err := compiler.ResolvePackParams(entry.Pack.Spec.Scaffold.Params, packParams)
			if err != nil {
				return nil, fmt.Errorf("service %s (%s): %w", svc.Name, packName, err)
			}
			if variant != "" {
				resolved["variant"] = variant
			}
			if action != "" {
				resolved["action"] = action
			}
			for _, out := range entry.Pack.Spec.Scaffold.ActiveOutputs(variant, action) {
				tplPath := out.Template
				if entry.Pack.SourceDir != "" {
					tplPath = path.Join(entry.Pack.SourceDir, out.Template)
				}
				tplBytes, err := entry.PackFS.ReadFile(tplPath)
				if err != nil {
					return nil, err
				}
				rendered, err := tpl.Render(tplPath, string(tplBytes), resolved)
				if err != nil {
					return nil, err
				}
				dest := tpl.ExpandPlaceholders(out.To, resolved)
				op, err := fm.WriteManaged(dest, rendered, true)
				if err != nil {
					return nil, err
				}
				recordOp(dest, op)
			}
			for _, wp := range entry.Pack.Spec.Scaffold.ActiveWiringPatches(variant, action) {
				destRel := tpl.ExpandPlaceholders(wp.File, resolved)
				anchor := tpl.ExpandPlaceholders(wp.Anchor, resolved)
				dedupKey := tpl.ExpandPlaceholders(wp.DedupKey, resolved)
				var snippetBytes []byte
				if wp.Template != "" {
					tplPath := wp.Template
					if entry.Pack.SourceDir != "" {
						tplPath = path.Join(entry.Pack.SourceDir, wp.Template)
					}
					rawTpl, err := entry.PackFS.ReadFile(tplPath)
					if err != nil {
						return nil, err
					}
					snippetBytes, err = tpl.Render(tplPath, string(rawTpl), resolved)
					if err != nil {
						return nil, err
					}
				} else {
					snippetBytes, err = tpl.Render("wiring:"+wp.ID, wp.Content, resolved)
					if err != nil {
						return nil, err
					}
				}
				outcome, err := fm.PatchAnchor(destRel, anchor, dedupKey, string(snippetBytes))
				if err != nil {
					return nil, fmt.Errorf("service %s wiring patch %q: %w", svc.Name, wp.ID, err)
				}
				if outcome == fsx.PatchApplied {
					recordOp(destRel, fsx.OpUpdated)
				}
			}
		}

		mainPath := path.Join("cmd", svc.BinaryName, "main.go")
		if op, err := fm.WriteManaged(mainPath, []byte(mainSrc), true); err != nil {
			return nil, err
		} else {
			recordOp(mainPath, op)
		}

		if cfgSrc != "" {
			cfgPath := path.Join("configs", svc.BinaryName+".yaml")
			if op, err := fm.WriteManaged(cfgPath, []byte(cfgSrc), true); err != nil {
				return nil, err
			} else {
				recordOp(cfgPath, op)
			}
		}
	}

	// 3. Build & Deployment Infrastructure (Makefile, Dockerfiles, Deployment manifests)
	infraFiles := buildInfraArtifacts(&bp)
	infraKeys := make([]string, 0, len(infraFiles))
	for k := range infraFiles {
		infraKeys = append(infraKeys, k)
	}
	sort.Strings(infraKeys)
	for _, rel := range infraKeys {
		op, err := fm.WriteManaged(rel, []byte(infraFiles[rel]), true)
		if err != nil {
			return nil, err
		}
		recordOp(rel, op)
	}

	// 4. Born-Governed .invar/config.yaml + .invar/architecture.yaml synchronization
	cfgYAML := renderDefaultConfigYAML(&bp)
	if op, err := fm.WriteManaged(".invar/config.yaml", []byte(cfgYAML), true); err != nil {
		return nil, err
	} else {
		recordOp(".invar/config.yaml", op)
	}

	archBytes, err := syncArchitectureYAML(wsFS, &bp)
	if err != nil {
		return nil, err
	}
	// Always update .invar/architecture.yaml so newly added services in blueprint.yaml are registered
	archFM := fsx.NewFileManager(wsFS, true, dryRun)
	if op, err := archFM.WriteManaged(".invar/architecture.yaml", archBytes, false); err != nil {
		return nil, err
	} else {
		recordOp(".invar/architecture.yaml", op)
	}

	return &ApplyResult{
		BlueprintPath:    blueprintRelPath,
		DryRun:           dryRun,
		ServicesApplied:  appliedSvcs,
		CreatedOrUpdated: created,
		SkippedExisting:  skipped,
		SynchronizedArch: true,
		NextSteps: []string{
			"Run `invar check --profile fast` to verify born-governed architectural boundaries",
			"Use `invar arch map <dir>` + `invar new <pack>` to add incremental resources, controllers, jobs, or consumers",
			"Run `invar verify --profile task` to execute affected builds and race tests",
		},
	}, nil
}

func validateBlueprint(bp *Blueprint, file string) error {
	if bp.APIVersion != compiler.ExpectedAPIVersion {
		return fmt.Errorf("%s: unsupported apiVersion %q (expected %q)", file, bp.APIVersion, compiler.ExpectedAPIVersion)
	}
	if bp.Kind != "Blueprint" {
		return fmt.Errorf("%s: unexpected kind %q (expected Blueprint)", file, bp.Kind)
	}
	if strings.TrimSpace(bp.Metadata.ModulePath) == "" {
		return fmt.Errorf("%s: metadata.modulePath is required", file)
	}
	if strings.TrimSpace(bp.Metadata.Name) == "" {
		parts := strings.Split(bp.Metadata.ModulePath, "/")
		bp.Metadata.Name = parts[len(parts)-1]
	}
	if len(bp.Spec.Services) == 0 {
		return fmt.Errorf("%s: spec.services must declare at least one service", file)
	}
	seenBin := make(map[string]bool)
	seenName := make(map[string]bool)
	for i := range bp.Spec.Services {
		s := &bp.Spec.Services[i]
		s.Name = tpl.ToFlatLower(nonEmpty(s.Name, s.BinaryName))
		if s.BinaryName == "" {
			s.BinaryName = bp.Metadata.Name + "-" + s.Name
		}
		if seenBin[s.BinaryName] {
			return fmt.Errorf("%s: duplicate service binaryName %q", file, s.BinaryName)
		}
		seenBin[s.BinaryName] = true
		if seenName[s.Name] {
			return fmt.Errorf("%s: duplicate service name %q", file, s.Name)
		}
		seenName[s.Name] = true
		switch s.Archetype {
		case ArchetypeWebServer, ArchetypeJobServer, ArchetypeMQServer, ArchetypeMCPServer,
			ArchetypeCLITool, ArchetypeAPIServer, ArchetypeControllerManager, ArchetypeOperator:
		default:
			return fmt.Errorf("%s: service %q has unsupported archetype %q", file, s.BinaryName, s.Archetype)
		}
		if s.Archetype == ArchetypeWebServer {
			switch strings.ToLower(strings.TrimSpace(s.Transport)) {
			case "", TransportHTTP:
				s.Transport = TransportHTTP
			case TransportGin:
				s.Transport = TransportGin
			case TransportEcho:
				s.Transport = TransportEcho
			case TransportGRPC:
				s.Transport = TransportGRPC
			case TransportKratos:
				s.Transport = TransportKratos
			default:
				return fmt.Errorf("%s: service %q has unsupported webserver transport %q (expected http, gin, echo, grpc, or kratos)", file, s.BinaryName, s.Transport)
			}
		}
		if s.Archetype == ArchetypeControllerManager || s.Archetype == ArchetypeOperator {
			switch strings.ToLower(strings.TrimSpace(s.Runtime)) {
			case "", RuntimePortable:
				s.Runtime = RuntimePortable
			case RuntimeControllerRuntime:
				s.Runtime = RuntimeControllerRuntime
			default:
				return fmt.Errorf("%s: service %q has unsupported controller runtime %q (expected portable or controller-runtime)", file, s.BinaryName, s.Runtime)
			}
		}
		if s.Domain == "" {
			if s.Archetype == ArchetypeOperator {
				s.Domain = "k8s." + tpl.ToFlatLower(bp.Metadata.Name) + ".io"
			} else {
				s.Domain = tpl.ToFlatLower(bp.Metadata.Name) + ".io"
			}
		}
		if s.APIVersion == "" {
			s.APIVersion = "v1alpha1"
		}
		if len(s.Groups) == 0 {
			s.Groups = []string{"core"}
		}
		if s.StarterKind == "" {
			s.StarterKind = "Item"
		}
	}
	return nil
}

func buildServicePlan(modPath string, svc ServiceSpec) (packName string, params map[string]any, extraFiles map[string]string, mainSrc string, cfgSrc string, err error) {
	svcRoot := "internal/" + svc.Name
	kindPascal := tpl.ToPascal(svc.StarterKind)
	kindLower := tpl.ToFlatLower(svc.StarterKind)
	kindKebab := tpl.ToKebab(svc.StarterKind)
	grpLower := tpl.ToFlatLower(svc.Groups[0])

	switch svc.Archetype {
	case ArchetypeWebServer:
		if svc.Transport == TransportGin {
			packName = "service/gin-resource"
			params = map[string]any{
				"kind":        kindPascal,
				"serviceRoot": svcRoot,
				"modulePath":  modPath,
			}
			mainSrc = renderWebFrameworkMainGo(modPath, svc, "gin")
			cfgSrc = fmt.Sprintf("server:\n  name: %s\n  transport: gin\n  httpAddr: 127.0.0.1:8080\n", svc.BinaryName)
			break
		}
		if svc.Transport == TransportEcho {
			packName = "service/echo-resource"
			params = map[string]any{
				"kind":        kindPascal,
				"serviceRoot": svcRoot,
				"modulePath":  modPath,
			}
			mainSrc = renderWebFrameworkMainGo(modPath, svc, "echo")
			cfgSrc = fmt.Sprintf("server:\n  name: %s\n  transport: echo\n  httpAddr: 127.0.0.1:8080\n", svc.BinaryName)
			break
		}
		if svc.Transport == TransportGRPC {
			packName = "service/grpc-resource"
			params = map[string]any{
				"kind":        kindPascal,
				"serviceRoot": svcRoot,
				"protoRoot":   "pkg/api",
				"apiPackage":  svc.Name,
				"apiVersion":  "v1",
				"modulePath":  modPath,
			}
			mainSrc = renderGRPCMainGo(modPath, svc)
			cfgSrc = fmt.Sprintf("server:\n  name: %s\n  transport: grpc\n  grpcAddr: 127.0.0.1:9090\n", svc.BinaryName)
			break
		}
		if svc.Transport == TransportKratos {
			packName = "service/kratos-resource"
			params = map[string]any{
				"kind":        kindPascal,
				"serviceRoot": svcRoot,
				"protoRoot":   "pkg/api",
				"apiPackage":  svc.Name,
				"apiVersion":  "v1",
				"modulePath":  modPath,
			}
			mainSrc = renderKratosMainGo(modPath, svc)
			cfgSrc = fmt.Sprintf("server:\n  name: %s\n  transport: kratos\n  httpAddr: 127.0.0.1:8080\n  grpcAddr: 127.0.0.1:9090\n", svc.BinaryName)
			break
		}
		packName = "service/http-resource"
		params = map[string]any{
			"kind":        kindPascal,
			"serviceRoot": svcRoot,
			"modulePath":  modPath,
		}
		mainSrc = fmt.Sprintf(`package main

import (
	"log/slog"
	"net/http"
	"os"

	"%s/%s/biz/%s"
	"%s/%s/handler"
	"%s/%s/store"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	st := store.New%sStore()
	svc := %s.NewService(st)
	handler.New%sHandler(svc).RegisterRoutes(mux)

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	slog.Info("starting webserver", "binary", %q, "addr", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		slog.Error("webserver exited", "error", err)
		os.Exit(1)
	}
}
`, modPath, svcRoot, kindLower, modPath, svcRoot, modPath, svcRoot, kindPascal, kindLower, kindPascal, svc.BinaryName)
		cfgSrc = fmt.Sprintf("server:\n  name: %s\n  httpAddr: 127.0.0.1:8080\n", svc.BinaryName)

	case ArchetypeJobServer:
		packName = "worker/async-job"
		params = map[string]any{
			"kind":       kindPascal,
			"workerRoot": svcRoot,
			"modulePath": modPath,
		}
		mainSrc = renderJobRuntimeMainGo(modPath, svc)
		cfgSrc = fmt.Sprintf("job:\n  name: %s\n  concurrency: 4\n  batchSize: 50\n", svc.BinaryName)

	case ArchetypeMQServer:
		packName = "event/mq-consumer"
		params = map[string]any{
			"kind":       kindPascal,
			"mqRoot":     svcRoot,
			"modulePath": modPath,
		}
		mainSrc = renderMQRuntimeMainGo(modPath, svc)
		cfgSrc = fmt.Sprintf("mq:\n  name: %s\n  brokers: [\"127.0.0.1:9092\"]\n  groupId: %s-group\n", svc.BinaryName, svc.BinaryName)

	case ArchetypeMCPServer:
		ns := grpLower
		packName = "mcp/tool-namespace"
		params = map[string]any{
			"namespace":  ns,
			"tool":       kindPascal,
			"mcpRoot":    svcRoot,
			"modulePath": modPath,
		}
		mainSrc = fmt.Sprintf(`package main

import (
	"log/slog"
	"os"

	"%s/%s/tool/%s"
)

func main() {
	spec := %s.%sToolSpec()
	slog.New(slog.NewJSONHandler(os.Stderr, nil)).Info("mcpserver registered tool", "binary", %q, "tool", spec.Qualified)
}
`, modPath, svcRoot, ns, ns, kindPascal, svc.BinaryName)
		cfgSrc = fmt.Sprintf("mcp:\n  name: %s\n  transport: stdio\n  httpAddr: 127.0.0.1:8081\n", svc.BinaryName)

	case ArchetypeCLITool:
		cliRoot := svcRoot + "/cmd"
		packName = "cli/kubectl-command"
		params = map[string]any{
			"name":       kindKebab,
			"cliRoot":    cliRoot,
			"modulePath": modPath,
		}
		mainSrc = fmt.Sprintf(`package main

import (
	"context"
	"fmt"
	"os"

	"%s/%s/%s"
)

func main() {
	opts := %s.New%sOptions(%s.IOStreams{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr})
	if err := opts.Complete(os.Args[1:]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := opts.Validate(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := opts.Run(context.Background()); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
`, modPath, cliRoot, kindKebab, kindLower, kindPascal, kindLower)

	case ArchetypeAPIServer:
		regRoot := svcRoot + "/registry"
		packName = "k8s/apiserver-group"
		params = map[string]any{
			"group":        grpLower,
			"version":      svc.APIVersion,
			"kind":         kindPascal,
			"domain":       svc.Domain,
			"apisRoot":     "pkg/apis",
			"registryRoot": regRoot,
			"modulePath":   modPath,
		}
		mainSrc = fmt.Sprintf(`package main

import (
	"log/slog"

	_ "%s/pkg/apis/%s/install"
	"%s/pkg/apis/%s/%s"
	%srest "%s/%s/%s/rest"
)

func main() {
	prov := %srest.RESTStorageProvider{}
	_, _ = prov.NewRESTStorage(nil)
	slog.Info("declarative apiserver initialized", "binary", %q, "group", %s.GroupName)
}
`, modPath, grpLower, modPath, grpLower, svc.APIVersion, grpLower, modPath, regRoot, grpLower, grpLower, svc.BinaryName, svc.APIVersion)
		cfgSrc = fmt.Sprintf("apiserver:\n  name: %s\n  domain: %s\n  etcdPrefix: /registry/%s\n", svc.BinaryName, svc.Domain, svc.Domain)

	case ArchetypeControllerManager:
		packName = "k8s/controller"
		params = map[string]any{
			"group":          grpLower,
			"kind":           kindPascal,
			"version":        svc.APIVersion,
			"domain":         svc.Domain,
			"apisRoot":       "pkg/apis",
			"controllerRoot": svcRoot,
			"binaryName":     svc.BinaryName,
			"runtime":        svc.Runtime,
			"modulePath":     modPath,
		}
		if svc.Runtime == RuntimeControllerRuntime {
			extraFiles = buildControllerRuntimeAppFiles(modPath, svc)
			for k, v := range buildStandaloneControllerAPIFiles(svc) {
				extraFiles[k] = v
			}
			mainSrc = renderControllerRuntimeMainGo(modPath, svc)
		} else {
			mainSrc = fmt.Sprintf(`package main

import (
	"log/slog"

	"%s/%s/%s/%s"
)

func main() {
	ctrl := %s.NewController(nil, nil)
	_ = ctrl
	slog.Info("controller-manager registered descriptor", "binary", %q, "controller", %s.ControllerName)
}
`, modPath, svcRoot, grpLower, kindLower, kindLower, svc.BinaryName, kindLower)
		}
		cfgSrc = fmt.Sprintf("controllerManager:\n  name: %s\n  runtime: %s\n  controllers: [\"*\"]\n", svc.BinaryName, svc.Runtime)

	case ArchetypeOperator:
		packName = "k8s/native-crd-group"
		params = map[string]any{
			"group":           grpLower,
			"version":         svc.APIVersion,
			"kind":            kindPascal,
			"domain":          svc.Domain,
			"apisRoot":        "pkg/apis",
			"crdManifestDir":  "manifests/crd",
			"rbacManifestDir": "manifests/rbac",
			"binaryName":      svc.BinaryName,
			"runtime":         svc.Runtime,
			"modulePath":      modPath,
		}
		if svc.Runtime == RuntimeControllerRuntime {
			extraFiles = buildControllerRuntimeAppFiles(modPath, svc)
			mainSrc = renderControllerRuntimeMainGo(modPath, svc)
		} else {
			mainSrc = fmt.Sprintf(`package main

import (
	"log/slog"

	"%s/internal/controller/%s/%s"
	"%s/pkg/apis/%s/%s"
)

func main() {
	rec := %s.NewReconciler(nil)
	_ = rec
	slog.Info("operator initialized", "binary", %q, "group", %s.GroupName, "controller", %s.ControllerName)
}
`, modPath, grpLower, kindLower, modPath, grpLower, svc.APIVersion, kindLower, svc.BinaryName, svc.APIVersion, kindLower)
		}
		cfgSrc = fmt.Sprintf("operator:\n  name: %s\n  runtime: %s\n  leaderElect: true\n", svc.BinaryName, svc.Runtime)
	}

	return packName, params, extraFiles, mainSrc, cfgSrc, nil
}
