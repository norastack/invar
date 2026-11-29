package blueprint

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/internal/invar/fsx"
	"github.com/LiangNing7/invar/internal/invar/tpl"
)

func buildInfraArtifacts(bp *Blueprint) map[string]string {
	out := make(map[string]string)

	var bins []string
	for _, s := range bp.Spec.Services {
		bins = append(bins, s.BinaryName)
	}
	binList := strings.Join(bins, " ")

	// 1. Makefile generation (none | unstructured | structured)
	withProto := hasProtoService(bp)
	withKratos := hasKratosService(bp)
	extraInclude := ""
	httpOutProto := ""
	httpOutVerify := ""
	if withKratos {
		extraInclude = " -I third_party/protobuf"
		httpOutProto = fmt.Sprintf(" \\\n\t\t\t--go-http_out=. --go-http_opt=module=%s", bp.Metadata.ModulePath)
		httpOutVerify = fmt.Sprintf(" \\\n\t\t\t--go-http_out=\"$$TMP_DIR\" --go-http_opt=module=%s", bp.Metadata.ModulePath)
	}
	protoMakeRules := fmt.Sprintf(`.PHONY: proto verify-proto
PROTO_FILES := $(shell find pkg/api -name '*.proto' 2>/dev/null | sort)

proto:
	@if [ -n "$(PROTO_FILES)" ]; then \
		protoc -I pkg/api%s \
			--go_out=. --go_opt=module=%s \
			--go-grpc_out=. --go-grpc_opt=module=%s%s \
			$(PROTO_FILES); \
	fi

verify-proto:
	@if [ -n "$(PROTO_FILES)" ]; then \
		TMP_DIR=$$(mktemp -d); \
		trap 'rm -rf "$$TMP_DIR"' EXIT; \
		protoc -I pkg/api%s \
			--go_out="$$TMP_DIR" --go_opt=module=%s \
			--go-grpc_out="$$TMP_DIR" --go-grpc_opt=module=%s%s \
			$(PROTO_FILES); \
		for f in $$(cd "$$TMP_DIR" && find . -type f | sort); do \
			rel=$${f#./}; \
			if [ ! -f "$$rel" ]; then \
				echo "missing generated file: $$rel (run make proto)"; \
				exit 1; \
			fi; \
			diff -u "$$rel" "$$TMP_DIR/$$rel" || { echo "proto codegen drift detected in $$rel (run make proto)"; exit 1; }; \
		done; \
	fi
`, extraInclude, bp.Metadata.ModulePath, bp.Metadata.ModulePath, httpOutProto,
		extraInclude, bp.Metadata.ModulePath, bp.Metadata.ModulePath, httpOutVerify)

	switch strings.ToLower(bp.Metadata.MakefileMode) {
	case "none":
	case "structured":
		out["scripts/make-rules/golang.mk"] = fmt.Sprintf(`BINS ?= %s

.PHONY: go.build go.test
go.build:
	@for bin in $(BINS); do \
		echo "==> Building $$bin"; \
		CGO_ENABLED=0 go build -trimpath -o _output/$$bin ./cmd/$$bin; \
	done

go.test:
	go test -race -count=1 ./...
`, binList)
		out["scripts/make-rules/invar.mk"] = `.PHONY: invar.check invar.verify
invar.check:
	invar check --profile fast

invar.verify:
	invar verify --profile ci
`
		if withProto {
			out["scripts/make-rules/proto.mk"] = protoMakeRules
			out["Makefile"] = `include scripts/make-rules/golang.mk
include scripts/make-rules/proto.mk
include scripts/make-rules/invar.mk

.PHONY: build test check verify clean
build: go.build
test: go.test
check: invar.check
verify: invar.verify
clean:
	rm -rf _output
`
		} else {
			out["Makefile"] = `include scripts/make-rules/golang.mk
include scripts/make-rules/invar.mk

.PHONY: build test check verify clean
build: go.build
test: go.test
check: invar.check
verify: invar.verify
clean:
	rm -rf _output
`
		}
	default: // unstructured
		mk := fmt.Sprintf(`BINS ?= %s

.PHONY: build test check verify clean
build:
	@for bin in $(BINS); do \
		echo "==> Building $$bin"; \
		CGO_ENABLED=0 go build -trimpath -o _output/$$bin ./cmd/$$bin; \
	done

test:
	go test -race -count=1 ./...

check:
	invar check --profile fast

verify:
	invar verify --profile ci

clean:
	rm -rf _output
`, binList)
		if withProto {
			mk += "\n" + protoMakeRules
		}
		out["Makefile"] = mk
	}

	// 2. Dockerfile generation (none | runtime-only | multi-stage | combined) x distroless (always | never | auto)
	baseRuntime := "gcr.io/distroless/static-debian12:nonroot"
	if strings.EqualFold(bp.Metadata.Image.DistrolessMode, "never") {
		baseRuntime = "debian:bookworm-slim"
	}
	switch strings.ToLower(bp.Metadata.Image.DockerfileMode) {
	case "", "none":
	case "combined":
		out["build/docker/Dockerfile"] = fmt.Sprintf(`FROM golang:1.24 AS builder
ARG BINARY
WORKDIR /workspace
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/app ./cmd/${BINARY}

FROM %s
COPY --from=builder /out/app /app
ENTRYPOINT ["/app"]
`, baseRuntime)
	case "runtime-only":
		for _, s := range bp.Spec.Services {
			out[fmt.Sprintf("build/docker/%s/Dockerfile", s.BinaryName)] = fmt.Sprintf(`FROM %s
COPY _output/%s /%s
ENTRYPOINT ["/%s"]
`, baseRuntime, s.BinaryName, s.BinaryName, s.BinaryName)
		}
	default: // multi-stage
		for _, s := range bp.Spec.Services {
			out[fmt.Sprintf("build/docker/%s/Dockerfile", s.BinaryName)] = fmt.Sprintf(`FROM golang:1.24 AS builder
WORKDIR /workspace
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/%s ./cmd/%s

FROM %s
COPY --from=builder /out/%s /%s
ENTRYPOINT ["/%s"]
`, s.BinaryName, s.BinaryName, baseRuntime, s.BinaryName, s.BinaryName, s.BinaryName)
		}
	}

	// 3. Deployment manifests (none | docker | kubernetes | systemd)
	regPrefix := strings.TrimSuffix(nonEmpty(bp.Metadata.Image.RegistryPrefix, "ghcr.io/local"), "/")
	switch strings.ToLower(bp.Metadata.DeploymentMethod) {
	case "", "none":
	case "docker":
		var buf bytes.Buffer
		buf.WriteString("services:\n")
		for _, s := range bp.Spec.Services {
			if s.Archetype == ArchetypeCLITool {
				continue
			}
			fmt.Fprintf(&buf, "  %s:\n    image: %s/%s:latest\n    restart: unless-stopped\n", s.BinaryName, regPrefix, s.BinaryName)
		}
		out["manifests/docker-compose.yaml"] = buf.String()

	case "systemd":
		for _, s := range bp.Spec.Services {
			if s.Archetype == ArchetypeCLITool {
				continue
			}
			out[fmt.Sprintf("manifests/systemd/%s.service", s.BinaryName)] = fmt.Sprintf(`[Unit]
Description=%s (%s)
After=network.target

[Service]
Type=simple
ExecStart=/usr/local/bin/%s
Restart=on-failure

[Install]
WantedBy=multi-user.target
`, s.BinaryName, s.Archetype, s.BinaryName)
		}

	case "kubernetes":
		for _, s := range bp.Spec.Services {
			if s.Archetype == ArchetypeCLITool {
				continue
			}
			out[fmt.Sprintf("manifests/deploy/%s.yaml", s.BinaryName)] = fmt.Sprintf(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: %s
  labels:
    app.kubernetes.io/name: %s
spec:
  replicas: 1
  selector:
    matchLabels:
      app.kubernetes.io/name: %s
  template:
    metadata:
      labels:
        app.kubernetes.io/name: %s
    spec:
      securityContext:
        runAsNonRoot: true
      containers:
        - name: %s
          image: %s/%s:latest
`, s.BinaryName, s.BinaryName, s.BinaryName, s.BinaryName, s.BinaryName, regPrefix, s.BinaryName)
		}
	}

	return out
}

func renderDefaultConfigYAML(bp *Blueprint) string {
	manifestIncludes := `["manifests/**"]`
	if hasProtoService(bp) {
		manifestIncludes = `["manifests/**", "pkg/api/**/*.proto"]`
	}
	profilesBlock := ""
	if hasControllerRuntimeService(bp) || hasProtoService(bp) || hasGinService(bp) || hasEchoService(bp) {
		profilesBlock = `  profiles:
    fast:
      timeout: 45s
      phase: completion
      analyzers: [arch.*, archetype.*, suppression.*, go.*, manifest.*]
`
	}
	return fmt.Sprintf(`apiVersion: invar.dev/v1alpha1
kind: Config
metadata:
  project: %s
spec:
  drivers:
    - language: go
      include: ["./..."]
    - language: manifest
      include: %s
  governance:
    forbidInlineSuppressions: true
    enableBuiltinCardChecks: true
%s`, bp.Metadata.Name, manifestIncludes, profilesBlock)
}

func syncArchitectureYAML(wsFS fsx.FS, bp *Blueprint) ([]byte, error) {
	var arch compiler.ArchitectureMap
	if existing, err := wsFS.ReadFile(".invar/architecture.yaml"); err == nil && len(bytes.TrimSpace(existing)) > 0 {
		if decErr := compiler.DecodeStrictYAML(".invar/architecture.yaml", existing, &arch); decErr != nil {
			return nil, decErr
		}
	} else {
		arch = compiler.ArchitectureMap{
			APIVersion: compiler.ExpectedAPIVersion,
			Kind:       "ArchitectureMap",
			Metadata: compiler.Metadata{
				Name: bp.Metadata.Name + "-architecture",
			},
			Spec: compiler.ArchitectureSpec{
				GlobalInvariants: compiler.GlobalInvariants{
					NoDependencyCycles:       true,
					RequireFullUnitOwnership: true,
					RequireDirectDepRegistry: true,
				},
			},
		}
	}

	compIndex := make(map[string]int, len(arch.Spec.Components))
	for i, c := range arch.Spec.Components {
		compIndex[c.Name] = i
	}
	bindIndex := make(map[string]int, len(arch.Spec.ArchetypeBindings))
	for i, b := range arch.Spec.ArchetypeBindings {
		bindIndex[b.ID] = i
	}

	upsertComp := func(c compiler.ComponentSpec) {
		if idx, ok := compIndex[c.Name]; ok {
			arch.Spec.Components[idx].ComposedBy = mergeUnique(arch.Spec.Components[idx].ComposedBy, c.ComposedBy...)
			return
		}
		compIndex[c.Name] = len(arch.Spec.Components)
		arch.Spec.Components = append(arch.Spec.Components, c)
	}
	upsertBind := func(b compiler.ArchetypeBinding) {
		if idx, ok := bindIndex[b.ID]; ok {
			arch.Spec.ArchetypeBindings[idx] = b
			return
		}
		bindIndex[b.ID] = len(arch.Spec.ArchetypeBindings)
		arch.Spec.ArchetypeBindings = append(arch.Spec.ArchetypeBindings, b)
	}

	confineIndex := make(map[string]int, len(arch.Spec.ExternalDependencies.Confined))
	for i, cf := range arch.Spec.ExternalDependencies.Confined {
		confineIndex[cf.ID] = i
	}
	upsertConfined := func(cf compiler.ConfinedDepRule) {
		if idx, ok := confineIndex[cf.ID]; ok {
			arch.Spec.ExternalDependencies.Confined[idx].AllowIn = mergeUnique(arch.Spec.ExternalDependencies.Confined[idx].AllowIn, cf.AllowIn...)
			return
		}
		confineIndex[cf.ID] = len(arch.Spec.ExternalDependencies.Confined)
		arch.Spec.ExternalDependencies.Confined = append(arch.Spec.ExternalDependencies.Confined, cf)
	}

	for _, svc := range bp.Spec.Services {
		compRoot := "cmd/" + svc.BinaryName
		compGlob := compRoot + "/**"
		arch.Spec.GlobalInvariants.CompositionRoots = mergeUnique(arch.Spec.GlobalInvariants.CompositionRoots, compGlob)
		svcRoot := "internal/" + svc.Name
		groups := normalizedLowerSlice(svc.Groups)

		switch svc.Archetype {
		case ArchetypeWebServer:
			if svc.Transport == TransportGin {
				upsertConfined(compiler.ConfinedDepRule{
					ID:       "INV-GIN-CONFINED",
					Packages: []string{"github.com/gin-gonic/gin", "github.com/gin-gonic/gin/**"},
					AllowIn: []string{
						compGlob,
						svcRoot + "/server/**",
						svcRoot + "/handler/**",
					},
					Rationale: "Gin HTTP framework must remain confined to server, handler adapters, and composition roots.",
				})
				upsertComp(compiler.ComponentSpec{
					Name:       svc.Name,
					Root:       svcRoot,
					ComposedBy: []string{compGlob},
					Pattern:    "hexagonal",
					Rings: map[string]compiler.RingSpec{
						"domain": {
							Paths:  []string{svcRoot + "/model/**"},
							Purity: "stdlib-only",
						},
						"biz": {
							Paths:      []string{svcRoot + "/biz/**"},
							AllowRings: []string{"domain"},
							Purity:     "foundational-only",
						},
						"store": {
							Paths:      []string{svcRoot + "/store/**"},
							AllowRings: []string{"domain"},
						},
						"handler": {
							Paths:                          []string{svcRoot + "/handler/**"},
							AllowRings:                     []string{"domain", "biz"},
							RequireReachableFromComposedBy: true,
						},
						"server": {
							Paths:                          []string{svcRoot + "/server/**"},
							AllowRings:                     []string{"domain", "biz", "store", "handler"},
							RequireReachableFromComposedBy: true,
						},
					},
				})
				upsertBind(compiler.ArchetypeBinding{
					ID:   svc.Name + "-gin-resources",
					Uses: "service/gin-resource",
					With: map[string]any{
						"serviceRoot":         svcRoot,
						"mustBeReachableFrom": []string{compGlob},
					},
				})
				break
			}
			if svc.Transport == TransportEcho {
				upsertConfined(compiler.ConfinedDepRule{
					ID:       "INV-ECHO-CONFINED",
					Packages: []string{"github.com/labstack/echo/v4", "github.com/labstack/echo/v4/**"},
					AllowIn: []string{
						compGlob,
						svcRoot + "/server/**",
						svcRoot + "/handler/**",
					},
					Rationale: "Echo HTTP framework must remain confined to server, handler adapters, and composition roots.",
				})
				upsertComp(compiler.ComponentSpec{
					Name:       svc.Name,
					Root:       svcRoot,
					ComposedBy: []string{compGlob},
					Pattern:    "hexagonal",
					Rings: map[string]compiler.RingSpec{
						"domain": {
							Paths:  []string{svcRoot + "/model/**"},
							Purity: "stdlib-only",
						},
						"biz": {
							Paths:      []string{svcRoot + "/biz/**"},
							AllowRings: []string{"domain"},
							Purity:     "foundational-only",
						},
						"store": {
							Paths:      []string{svcRoot + "/store/**"},
							AllowRings: []string{"domain"},
						},
						"handler": {
							Paths:                          []string{svcRoot + "/handler/**"},
							AllowRings:                     []string{"domain", "biz"},
							RequireReachableFromComposedBy: true,
						},
						"server": {
							Paths:                          []string{svcRoot + "/server/**"},
							AllowRings:                     []string{"domain", "biz", "store", "handler"},
							RequireReachableFromComposedBy: true,
						},
					},
				})
				upsertBind(compiler.ArchetypeBinding{
					ID:   svc.Name + "-echo-resources",
					Uses: "service/echo-resource",
					With: map[string]any{
						"serviceRoot":         svcRoot,
						"mustBeReachableFrom": []string{compGlob},
					},
				})
				break
			}
			if svc.Transport == TransportGRPC {
				arch.Spec.GlobalInvariants.ClaimedPaths = mergeUnique(arch.Spec.GlobalInvariants.ClaimedPaths, "pkg/api/**")
				arch.Spec.ExternalDependencies.FoundationalAllowlist = mergeUnique(
					arch.Spec.ExternalDependencies.FoundationalAllowlist,
					"google.golang.org/protobuf/**",
				)
				upsertConfined(compiler.ConfinedDepRule{
					ID:       "INV-GRPC-CONFINED",
					Packages: []string{"google.golang.org/grpc", "google.golang.org/grpc/**"},
					AllowIn: []string{
						compGlob,
						svcRoot + "/server/**",
						svcRoot + "/handler/**",
						"pkg/api/**",
					},
					Rationale: "gRPC transport SDK must remain confined to server, handler, composition roots, and generated protobuf packages.",
				})
				upsertComp(compiler.ComponentSpec{
					Name:       svc.Name,
					Root:       svcRoot,
					ComposedBy: []string{compGlob},
					Pattern:    "hexagonal",
					Rings: map[string]compiler.RingSpec{
						"domain": {
							Paths:  []string{svcRoot + "/model/**"},
							Purity: "stdlib-only",
						},
						"biz": {
							Paths:      []string{svcRoot + "/biz/**"},
							AllowRings: []string{"domain"},
							Purity:     "foundational-only",
						},
						"store": {
							Paths:      []string{svcRoot + "/store/**"},
							AllowRings: []string{"domain"},
						},
						"handler": {
							Paths:                          []string{svcRoot + "/handler/**"},
							AllowRings:                     []string{"domain", "biz"},
							RequireReachableFromComposedBy: true,
						},
						"server": {
							Paths:                          []string{svcRoot + "/server/**"},
							AllowRings:                     []string{"domain", "biz", "store", "handler"},
							RequireReachableFromComposedBy: true,
						},
					},
				})
				upsertBind(compiler.ArchetypeBinding{
					ID:   svc.Name + "-grpc-resources",
					Uses: "service/grpc-resource",
					With: map[string]any{
						"serviceRoot":         svcRoot,
						"protoRoot":           "pkg/api",
						"apiPackage":          svc.Name,
						"apiVersion":          "v1",
						"mustBeReachableFrom": []string{compGlob},
					},
				})
				break
			}
			if svc.Transport == TransportKratos {
				arch.Spec.GlobalInvariants.ClaimedPaths = mergeUnique(arch.Spec.GlobalInvariants.ClaimedPaths, "pkg/api/**")
				arch.Spec.ExternalDependencies.FoundationalAllowlist = mergeUnique(
					arch.Spec.ExternalDependencies.FoundationalAllowlist,
					"google.golang.org/protobuf/**",
					"google.golang.org/genproto/googleapis/api/**",
				)
				upsertConfined(compiler.ConfinedDepRule{
					ID:       "INV-KRATOS-CONFINED",
					Packages: []string{"github.com/go-kratos/kratos/v2", "github.com/go-kratos/kratos/v2/**"},
					AllowIn: []string{
						compGlob,
						svcRoot + "/server/**",
						svcRoot + "/service/**",
						"pkg/api/**",
					},
					Rationale: "Go Kratos transport framework must remain confined to server, service adapters, composition roots, and generated HTTP bindings.",
				})
				upsertConfined(compiler.ConfinedDepRule{
					ID:       "INV-GRPC-CONFINED",
					Packages: []string{"google.golang.org/grpc", "google.golang.org/grpc/**"},
					AllowIn: []string{
						compGlob,
						svcRoot + "/server/**",
						"pkg/api/**",
					},
					Rationale: "gRPC transport SDK must remain confined to server transport layers, composition roots, and generated protobuf packages.",
				})
				upsertComp(compiler.ComponentSpec{
					Name:       svc.Name,
					Root:       svcRoot,
					ComposedBy: []string{compGlob},
					Pattern:    "hexagonal",
					Rings: map[string]compiler.RingSpec{
						"domain": {
							Paths:  []string{svcRoot + "/model/**"},
							Purity: "stdlib-only",
						},
						"biz": {
							Paths:      []string{svcRoot + "/biz/**"},
							AllowRings: []string{"domain"},
							Purity:     "foundational-only",
						},
						"store": {
							Paths:      []string{svcRoot + "/store/**"},
							AllowRings: []string{"domain"},
						},
						"service": {
							Paths:                          []string{svcRoot + "/service/**"},
							AllowRings:                     []string{"domain", "biz"},
							RequireReachableFromComposedBy: true,
						},
						"server": {
							Paths:                          []string{svcRoot + "/server/**"},
							AllowRings:                     []string{"domain", "biz", "store", "service"},
							RequireReachableFromComposedBy: true,
						},
					},
				})
				upsertBind(compiler.ArchetypeBinding{
					ID:   svc.Name + "-kratos-resources",
					Uses: "service/kratos-resource",
					With: map[string]any{
						"serviceRoot":         svcRoot,
						"protoRoot":           "pkg/api",
						"apiPackage":          svc.Name,
						"apiVersion":          "v1",
						"mustBeReachableFrom": []string{compGlob},
					},
				})
				break
			}
			upsertComp(compiler.ComponentSpec{
				Name:       svc.Name,
				Root:       svcRoot,
				ComposedBy: []string{compGlob},
				Pattern:    "hexagonal",
				Rings: map[string]compiler.RingSpec{
					"domain": {
						Paths:  []string{svcRoot + "/model/**"},
						Purity: "stdlib-only",
					},
					"biz": {
						Paths:      []string{svcRoot + "/biz/**"},
						AllowRings: []string{"domain", "store"},
						Purity:     "foundational-only",
					},
					"store": {
						Paths:      []string{svcRoot + "/store/**"},
						AllowRings: []string{"domain"},
					},
					"handler": {
						Paths:                          []string{svcRoot + "/handler/**"},
						AllowRings:                     []string{"domain", "biz"},
						RequireReachableFromComposedBy: true,
					},
				},
			})
			upsertBind(compiler.ArchetypeBinding{
				ID:   svc.Name + "-http-resources",
				Uses: "service/http-resource",
				With: map[string]any{
					"serviceRoot":         svcRoot,
					"mustBeReachableFrom": []string{compGlob},
				},
			})

		case ArchetypeJobServer:
			upsertComp(compiler.ComponentSpec{
				Name:       svc.Name,
				Root:       svcRoot,
				ComposedBy: []string{compGlob},
				Pattern:    "hexagonal",
				Rings: map[string]compiler.RingSpec{
					"watchers": {
						Paths:                          []string{svcRoot + "/watcher/**"},
						IsolateSiblings:                true,
						RequireReachableFromComposedBy: true,
					},
					"runtime": {
						Paths:                          []string{svcRoot + "/runtime/**"},
						AllowRings:                     []string{"watchers"},
						RequireReachableFromComposedBy: true,
					},
				},
			})
			upsertBind(compiler.ArchetypeBinding{
				ID:   svc.Name + "-async-jobs",
				Uses: "worker/async-job",
				With: map[string]any{
					"workerRoot":          svcRoot,
					"mustBeReachableFrom": []string{compGlob},
				},
			})

		case ArchetypeMQServer:
			upsertComp(compiler.ComponentSpec{
				Name:       svc.Name,
				Root:       svcRoot,
				ComposedBy: []string{compGlob},
				Pattern:    "hexagonal",
				Rings: map[string]compiler.RingSpec{
					"consumers": {
						Paths:                          []string{svcRoot + "/consumer/**"},
						IsolateSiblings:                true,
						RequireReachableFromComposedBy: true,
					},
					"runtime": {
						Paths:                          []string{svcRoot + "/runtime/**"},
						AllowRings:                     []string{"consumers"},
						RequireReachableFromComposedBy: true,
					},
				},
			})
			upsertBind(compiler.ArchetypeBinding{
				ID:   svc.Name + "-mq-consumers",
				Uses: "event/mq-consumer",
				With: map[string]any{
					"mqRoot":              svcRoot,
					"mustBeReachableFrom": []string{compGlob},
				},
			})

		case ArchetypeMCPServer:
			upsertComp(compiler.ComponentSpec{
				Name:       svc.Name,
				Root:       svcRoot,
				ComposedBy: []string{compGlob},
				Pattern:    "hexagonal",
				Rings: map[string]compiler.RingSpec{
					"tools": {
						Paths:                          []string{svcRoot + "/tool/**"},
						IsolateSiblings:                true,
						RequireReachableFromComposedBy: true,
					},
				},
			})
			upsertBind(compiler.ArchetypeBinding{
				ID:   svc.Name + "-mcp-tools",
				Uses: "mcp/tool-namespace",
				With: map[string]any{
					"mcpRoot":             svcRoot,
					"mustBeReachableFrom": []string{compGlob},
				},
			})

		case ArchetypeCLITool:
			upsertConfined(compiler.ConfinedDepRule{
				ID:       "INV-CLI-COBRA-CONFINED",
				Packages: []string{"github.com/spf13/cobra", "github.com/spf13/cobra/**"},
				AllowIn: []string{
					compGlob,
					svcRoot + "/cmd",
					svcRoot + "/cmd/**",
				},
				Rationale: "Cobra CLI framework must remain confined to CLI command trees and composition roots.",
			})
			upsertComp(compiler.ComponentSpec{
				Name:       svc.Name,
				Root:       svcRoot,
				ComposedBy: []string{compGlob},
				Pattern:    "layered",
				Rings: map[string]compiler.RingSpec{
					"core": {
						Paths: []string{
							svcRoot + "/cmd",
							svcRoot + "/cmd/util",
							svcRoot + "/cmd/util/**",
						},
						AllowRings: []string{"core"},
					},
					"commands": {
						Paths:                          []string{svcRoot + "/cmd/*"},
						AllowRings:                     []string{"core"},
						IsolateSiblings:                true,
						RequireReachableFromComposedBy: true,
					},
					"wiring": {
						Paths: []string{
							svcRoot + "/cmd/all",
							svcRoot + "/cmd/all/**",
						},
						AllowRings:                     []string{"core", "commands"},
						RequireReachableFromComposedBy: true,
					},
				},
			})
			upsertBind(compiler.ArchetypeBinding{
				ID:   svc.Name + "-cli-commands",
				Uses: "cli/kubectl-command",
				With: map[string]any{
					"cliRoot":             svcRoot + "/cmd",
					"mustBeReachableFrom": []string{compGlob},
				},
			})

		case ArchetypeAPIServer:
			arch.Spec.GlobalInvariants.ClaimedPaths = mergeUnique(arch.Spec.GlobalInvariants.ClaimedPaths, "pkg/apis/**")
			upsertComp(compiler.ComponentSpec{
				Name:       svc.Name,
				Root:       svcRoot,
				ComposedBy: []string{compGlob},
				Pattern:    "layered",
			})
			upsertBind(compiler.ArchetypeBinding{
				ID:   svc.Name + "-apiserver-groups",
				Uses: "k8s/apiserver-group",
				With: map[string]any{
					"groups":              groups,
					"apisRoot":            "pkg/apis",
					"registryRoot":        svcRoot + "/registry",
					"groupDomainPattern":  `[a-z0-9]+\.` + regexp.QuoteMeta(svc.Domain),
					"mustBeReachableFrom": []string{compGlob},
				},
			})

		case ArchetypeControllerManager:
			if svc.Runtime == RuntimeControllerRuntime {
				arch.Spec.GlobalInvariants.ClaimedPaths = mergeUnique(arch.Spec.GlobalInvariants.ClaimedPaths, "pkg/apis/**")
				arch.Spec.ExternalDependencies.FoundationalAllowlist = mergeUnique(
					arch.Spec.ExternalDependencies.FoundationalAllowlist,
					"github.com/go-logr/**",
					"k8s.io/apimachinery/**",
					"k8s.io/client-go/**",
					"sigs.k8s.io/controller-runtime/**",
				)
			}
			upsertComp(compiler.ComponentSpec{
				Name:       svc.Name,
				Root:       svcRoot,
				ComposedBy: []string{compGlob},
				Pattern:    "layered",
			})
			upsertBind(compiler.ArchetypeBinding{
				ID:   svc.Name + "-controllers",
				Uses: "k8s/controller",
				With: map[string]any{
					"groups":              groups,
					"controllerRoot":      svcRoot,
					"mustBeReachableFrom": []string{compGlob},
				},
			})

		case ArchetypeOperator:
			if svc.Runtime == RuntimeControllerRuntime {
				arch.Spec.ExternalDependencies.FoundationalAllowlist = mergeUnique(
					arch.Spec.ExternalDependencies.FoundationalAllowlist,
					"github.com/go-logr/**",
					"k8s.io/apimachinery/**",
					"k8s.io/client-go/**",
					"sigs.k8s.io/controller-runtime/**",
				)
			}
			arch.Spec.GlobalInvariants.ClaimedPaths = mergeUnique(arch.Spec.GlobalInvariants.ClaimedPaths, "pkg/apis/**", "internal/controller/**")
			upsertBind(compiler.ArchetypeBinding{
				ID:   svc.Name + "-operator-crds",
				Uses: "k8s/native-crd-group",
				With: map[string]any{
					"groups":              groups,
					"apisRoot":            "pkg/apis",
					"crdManifestDir":      "manifests/crd",
					"rbacManifestDir":     "manifests/rbac",
					"groupDomainPattern":  `[a-z0-9]+\.` + regexp.QuoteMeta(svc.Domain),
					"mustBeReachableFrom": []string{compGlob},
				},
			})
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&arch); err != nil {
		return nil, fmt.Errorf("encode architecture.yaml: %w", err)
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

func mergeUnique(existing []string, items ...string) []string {
	seen := make(map[string]bool, len(existing)+len(items))
	out := make([]string, 0, len(existing)+len(items))
	for _, s := range existing {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range items {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func normalizedLowerSlice(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, tpl.ToFlatLower(s))
	}
	return out
}

func detectModulePath(wsFS fsx.FS, fallback string) string {
	b, err := wsFS.ReadFile("go.mod")
	if err != nil {
		return fallback
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module "))
		}
	}
	return fallback
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}
