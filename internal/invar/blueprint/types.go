// Package blueprint implements born-governed multi-service project and service
// scaffolding from a declarative `.invar/blueprint.yaml` specification.
//
// Unlike traditional one-shot project generators that leave behind a static ledger,
// `blueprint.Apply` atomically scaffolds clean Go service entrypoints (HTTP, gRPC,
// controller-runtime Managers/Operators, async workers, CLI, MCP), build/container/
// deployment plumbing, AND synchronizes `.invar/architecture.yaml` (composition roots,
// hexagonal/layered rings, external dependency confinements, and PatternPack bindings)
// so every service is governed from its very first commit.
package blueprint

import "github.com/norastack/invar/pkg/report"

const (
	ArchetypeWebServer         = "webserver"
	ArchetypeJobServer         = "jobserver"
	ArchetypeMQServer          = "mqserver"
	ArchetypeMCPServer         = "mcpserver"
	ArchetypeCLITool           = "clitool"
	ArchetypeAPIServer         = "apiserver"
	ArchetypeControllerManager = "controller-manager"
	ArchetypeOperator          = "operator"

	TransportHTTP   = "http"
	TransportGin    = "gin"
	TransportEcho   = "echo"
	TransportGRPC   = "grpc"
	TransportKratos = "kratos"

	RuntimePortable          = "portable"
	RuntimeControllerRuntime = "controller-runtime"
)

// Blueprint models `.invar/blueprint.yaml`.
type Blueprint struct {
	APIVersion string            `yaml:"apiVersion" json:"apiVersion"`
	Kind       string            `yaml:"kind" json:"kind"`
	Metadata   BlueprintMetadata `yaml:"metadata" json:"metadata"`
	Spec       BlueprintSpec     `yaml:"spec" json:"spec"`
}

// BlueprintMetadata defines workspace-wide module, container, build, and deployment settings.
type BlueprintMetadata struct {
	Name             string      `yaml:"name" json:"name"`
	ModulePath       string      `yaml:"modulePath" json:"modulePath"`
	ShortDescription string      `yaml:"shortDescription,omitempty" json:"shortDescription,omitempty"`
	LongMessage      string      `yaml:"longMessage,omitempty" json:"longMessage,omitempty"`
	Author           string      `yaml:"author,omitempty" json:"author,omitempty"`
	Email            string      `yaml:"email,omitempty" json:"email,omitempty"`
	Image            ImageConfig `yaml:"image,omitempty" json:"image,omitempty"`
	DeploymentMethod string      `yaml:"deploymentMethod,omitempty" json:"deploymentMethod,omitempty"` // none | docker | kubernetes | systemd
	MakefileMode     string      `yaml:"makefileMode,omitempty" json:"makefileMode,omitempty"`         // none | unstructured | structured
}

// ImageConfig controls Dockerfile layout and base runtime image hardening.
type ImageConfig struct {
	RegistryPrefix string `yaml:"registryPrefix,omitempty" json:"registryPrefix,omitempty"`
	DockerfileMode string `yaml:"dockerfileMode,omitempty" json:"dockerfileMode,omitempty"` // none | runtime-only | multi-stage | combined
	DistrolessMode string `yaml:"distrolessMode,omitempty" json:"distrolessMode,omitempty"` // always | never | auto
}

// BlueprintSpec lists the services belonging to the workspace topology.
type Step struct {
	Pack    string         `yaml:"pack" json:"pack"`
	Variant string         `yaml:"variant,omitempty" json:"variant,omitempty"`
	Action  string         `yaml:"action,omitempty" json:"action,omitempty"`
	Params  map[string]any `yaml:"params,omitempty" json:"params,omitempty"`
}

type BlueprintSpec struct {
	Steps    []Step        `yaml:"steps,omitempty" json:"steps,omitempty"`
	Services []ServiceSpec `yaml:"services" json:"services"`
}

// ServiceSpec declares a single binary service and its architectural archetype.
type ServiceSpec struct {
	Name        string   `yaml:"name" json:"name"`
	BinaryName  string   `yaml:"binaryName" json:"binaryName"`
	Archetype   string   `yaml:"archetype" json:"archetype"`
	Transport   string   `yaml:"transport,omitempty" json:"transport,omitempty"` // http | gin | echo | grpc | kratos (for webserver)
	Runtime     string   `yaml:"runtime,omitempty" json:"runtime,omitempty"`     // portable | controller-runtime (for controller-manager / operator)
	Domain      string   `yaml:"domain,omitempty" json:"domain,omitempty"`
	APIVersion  string   `yaml:"apiVersion,omitempty" json:"apiVersion,omitempty"`
	Groups      []string `yaml:"groups,omitempty" json:"groups,omitempty"`
	StarterKind string   `yaml:"starterKind,omitempty" json:"starterKind,omitempty"`
}

// ApplyResult summarizes files and governance contracts created/updated by Apply.
type ApplyResult struct {
	Steps            []*report.ScaffoldResult `json:"steps,omitempty"`
	BlueprintPath    string                   `json:"blueprintPath"`
	DryRun           bool                     `json:"dryRun"`
	ServicesApplied  []string                 `json:"servicesApplied"`
	CreatedOrUpdated []string                 `json:"createdOrUpdated"`
	SkippedExisting  []string                 `json:"skippedExisting,omitempty"`
	SynchronizedArch bool                     `json:"synchronizedArch"`
	NextSteps        []string                 `json:"nextSteps,omitempty"`
}
