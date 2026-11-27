// Package manifest implements the Manifest/Schema Artifact Driver for Kubernetes
// YAML / CustomResourceDefinition manifests and Protobuf files.
//
// Architectural Invariant (INV-SELF-003): isolated from sibling drivers (golang, external).
package manifest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/LiangNing7/invar/internal/invar/convention/check"
	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

// Driver discovers K8s CRDs, YAML manifests, and Protobuf schema artifacts,
// and executes manifest-level semantic analyzers (e.g. manifest.k8s-rbac-binding).
type Driver struct{}

var _ ir.LanguageDriver = (*Driver)(nil)

// New creates a Manifest Driver.
func New() *Driver { return &Driver{} }

func (d *Driver) Language() string { return "manifest" }

func (d *Driver) BuildGraph(_ context.Context, opts ir.BuildOptions) (*ir.ProjectGraph, error) {
	pg := ir.NewProjectGraph("manifest", opts.RootDir)
	if len(opts.Include) == 0 {
		return pg, nil
	}

	_ = filepath.WalkDir(opts.RootDir, func(p string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if entry.Name() == ".git" || entry.Name() == "_output" || entry.Name() == "third_party" || entry.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(opts.RootDir, p)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if !check.MatchAnyGlob(opts.Include, relSlash) {
			return nil
		}

		switch {
		case strings.HasSuffix(relSlash, ".proto"):
			data, readErr := os.ReadFile(p)
			if readErr != nil {
				return nil
			}
			pg.Artifacts[relSlash] = parseProtoArtifact(relSlash, data)
		case strings.HasSuffix(relSlash, ".yaml") || strings.HasSuffix(relSlash, ".yml"):
			data, readErr := os.ReadFile(p)
			if readErr != nil {
				return nil
			}
			art := parseYAMLArtifact(relSlash, data)
			pg.Artifacts[relSlash] = art
		}
		return nil
	})
	return pg, nil
}

// SupportedAnalyzers returns the set of built-in Manifest semantic analyzer identifiers.
func SupportedAnalyzers() []string {
	return []string{
		"manifest.k8s-rbac-binding",
		"manifest.proto-contract",
	}
}

// RunSemanticChecks evaluates manifest semantic rules (such as manifest.k8s-rbac-binding and manifest.proto-contract).
func (d *Driver) RunSemanticChecks(_ context.Context, req ir.SemanticCheckRequest) ([]report.Diagnostic, error) {
	if len(req.Rules) == 0 || req.Graph == nil {
		return nil, nil
	}
	targetFilter := make(map[string]bool, len(req.TargetFiles))
	for _, tf := range req.TargetFiles {
		rel, err := filepath.Rel(req.RootDir, tf)
		if err == nil && !strings.HasPrefix(rel, "..") {
			targetFilter[filepath.ToSlash(rel)] = true
		} else {
			targetFilter[filepath.ToSlash(tf)] = true
		}
	}

	var diags []report.Diagnostic
	for _, rule := range req.Rules {
		switch rule.Analyzer {
		case "manifest.k8s-rbac-binding":
			diags = append(diags, evalK8sRBACBindings(req.RootDir, req.Graph, rule, targetFilter)...)
		case "manifest.proto-contract":
			diags = append(diags, evalProtoContract(req.RootDir, req.Graph, rule, targetFilter)...)
		}
	}
	return diags, nil
}

type k8sCRDHeader struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Spec       struct {
		Group string `yaml:"group"`
		Names struct {
			Kind   string `yaml:"kind"`
			Plural string `yaml:"plural"`
		} `yaml:"names"`
	} `yaml:"spec"`
}

func parseYAMLArtifact(relPath string, data []byte) *ir.Artifact {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc k8sCRDHeader
		err := dec.Decode(&doc)
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		if doc.Kind == "CustomResourceDefinition" && strings.HasPrefix(doc.APIVersion, "apiextensions.k8s.io/") {
			return &ir.Artifact{
				Path:         relPath,
				Kind:         "k8s-crd",
				APIGroup:     doc.Spec.Group,
				APIVersion:   doc.APIVersion,
				ResourceKind: doc.Spec.Names.Kind,
				Plural:       doc.Spec.Names.Plural,
			}
		}
	}
	return &ir.Artifact{
		Path: relPath,
		Kind: "yaml",
	}
}

type k8sManifestDoc struct {
	File       string
	Line       int
	APIVersion string
	Kind       string
	Name       string
	Namespace  string
	RoleRef    struct {
		Kind string
		Name string
	}
	Subjects []struct {
		Line      int
		Kind      string
		Name      string
		Namespace string
	}
	WorkloadServiceAccount string
	WorkloadSALine         int
}

func evalK8sRBACBindings(rootDir string, pg *ir.ProjectGraph, rule ir.SemanticRuleSpec, targetFilter map[string]bool) []report.Diagnostic {
	var docs []k8sManifestDoc
	serviceAccounts := make(map[string]bool)
	fileServiceAccounts := make(map[string][]string)
	roles := make(map[string]bool)
	clusterRoles := make(map[string]bool)

	for relPath, art := range pg.Artifacts {
		if art.Kind != "yaml" && art.Kind != "k8s-crd" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(rootDir, filepath.FromSlash(relPath)))
		if err != nil {
			continue
		}
		parsed := parseK8sManifestDocs(relPath, raw)
		for _, doc := range parsed {
			ns := defaultNS(doc.Namespace)
			switch doc.Kind {
			case "ServiceAccount":
				if doc.Name != "" {
					key := ns + "/" + doc.Name
					serviceAccounts[key] = true
					fileServiceAccounts[relPath] = append(fileServiceAccounts[relPath], key)
				}
			case "Role":
				if doc.Name != "" {
					roles[ns+"/"+doc.Name] = true
				}
			case "ClusterRole":
				if doc.Name != "" {
					clusterRoles[doc.Name] = true
				}
			}
			docs = append(docs, doc)
		}
	}

	var diags []report.Diagnostic
	for _, doc := range docs {
		if !matchesManifestRuleFile(rule, doc.File, targetFilter) {
			continue
		}
		ns := defaultNS(doc.Namespace)

		switch doc.Kind {
		case "RoleBinding", "ClusterRoleBinding":
			switch doc.RoleRef.Kind {
			case "ClusterRole":
				if doc.RoleRef.Name != "" && !isBuiltinClusterRole(doc.RoleRef.Name) && !clusterRoles[doc.RoleRef.Name] {
					diags = append(diags, makeManifestDiag(rule, doc.File, doc.Line, doc.Kind+"/"+doc.Name+":roleRef",
						fmt.Sprintf("%s %q references undeclared ClusterRole %q", doc.Kind, doc.Name, doc.RoleRef.Name)))
				}
			case "Role":
				if doc.Kind == "ClusterRoleBinding" {
					diags = append(diags, makeManifestDiag(rule, doc.File, doc.Line, doc.Kind+"/"+doc.Name+":roleRef",
						fmt.Sprintf("ClusterRoleBinding %q cannot reference namespaced Role %q", doc.Name, doc.RoleRef.Name)))
				} else if doc.RoleRef.Name != "" && !roles[ns+"/"+doc.RoleRef.Name] {
					diags = append(diags, makeManifestDiag(rule, doc.File, doc.Line, doc.Kind+"/"+doc.Name+":roleRef",
						fmt.Sprintf("RoleBinding %s/%s references undeclared Role %q in namespace %q", ns, doc.Name, doc.RoleRef.Name, ns)))
				}
			}

			localSAs := fileServiceAccounts[doc.File]
			for _, sub := range doc.Subjects {
				if sub.Kind != "ServiceAccount" {
					continue
				}
				if strings.TrimSpace(sub.Namespace) == "" {
					diags = append(diags, makeManifestDiag(rule, doc.File, sub.Line, doc.Kind+"/"+doc.Name+":subject:"+sub.Name,
						fmt.Sprintf("%s %q ServiceAccount subject %q must explicitly specify namespace", doc.Kind, doc.Name, sub.Name)))
					continue
				}
				subKey := strings.TrimSpace(sub.Namespace) + "/" + strings.TrimSpace(sub.Name)
				if !serviceAccounts[subKey] {
					diags = append(diags, makeManifestDiag(rule, doc.File, sub.Line, doc.Kind+"/"+doc.Name+":subject:"+subKey,
						fmt.Sprintf("%s %q binds undeclared ServiceAccount %q", doc.Kind, doc.Name, subKey)))
					continue
				}
				if len(localSAs) == 1 && localSAs[0] != subKey {
					diags = append(diags, makeManifestDiag(rule, doc.File, sub.Line, doc.Kind+"/"+doc.Name+":subject:"+subKey,
						fmt.Sprintf("%s %q binds ServiceAccount %q, mismatching local ServiceAccount %q declared in %s",
							doc.Kind, doc.Name, subKey, localSAs[0], doc.File)))
				}
			}

		case "Deployment", "StatefulSet", "DaemonSet", "Job":
			sa := strings.TrimSpace(doc.WorkloadServiceAccount)
			if sa != "" && sa != "default" {
				saKey := ns + "/" + sa
				if !serviceAccounts[saKey] {
					diags = append(diags, makeManifestDiag(rule, doc.File, doc.WorkloadSALine, doc.Kind+"/"+doc.Name+":serviceAccountName",
						fmt.Sprintf("%s %s/%s references undeclared ServiceAccount %q", doc.Kind, ns, doc.Name, saKey)))
				}
			}
		}
	}
	return diags
}

func parseK8sManifestDocs(relPath string, raw []byte) []k8sManifestDoc {
	var out []k8sManifestDoc
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var root yaml.Node
		err := dec.Decode(&root)
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
			continue
		}
		m := root.Content[0]
		if m.Kind != yaml.MappingNode {
			continue
		}
		var doc k8sManifestDoc
		doc.File = relPath
		doc.Line = m.Line
		doc.APIVersion, _ = mapScalar(m, "apiVersion")
		doc.Kind, _ = mapScalar(m, "kind")
		if doc.APIVersion == "" || doc.Kind == "" {
			continue
		}
		if meta := mapNode(m, "metadata"); meta != nil {
			doc.Name, _ = mapScalar(meta, "name")
			doc.Namespace, _ = mapScalar(meta, "namespace")
		}
		if roleRef := mapNode(m, "roleRef"); roleRef != nil {
			doc.RoleRef.Kind, _ = mapScalar(roleRef, "kind")
			doc.RoleRef.Name, _ = mapScalar(roleRef, "name")
		}
		if subs := mapNode(m, "subjects"); subs != nil && subs.Kind == yaml.SequenceNode {
			for _, item := range subs.Content {
				if item.Kind != yaml.MappingNode {
					continue
				}
				sKind, _ := mapScalar(item, "kind")
				sName, _ := mapScalar(item, "name")
				sNS, _ := mapScalar(item, "namespace")
				doc.Subjects = append(doc.Subjects, struct {
					Line      int
					Kind      string
					Name      string
					Namespace string
				}{
					Line:      item.Line,
					Kind:      sKind,
					Name:      sName,
					Namespace: sNS,
				})
			}
		}
		if spec := mapNode(m, "spec"); spec != nil {
			if tmpl := mapNode(spec, "template"); tmpl != nil {
				if podSpec := mapNode(tmpl, "spec"); podSpec != nil {
					if saVal, saLine := mapScalarWithLine(podSpec, "serviceAccountName"); saVal != "" {
						doc.WorkloadServiceAccount = saVal
						doc.WorkloadSALine = saLine
					}
				}
			}
		}
		out = append(out, doc)
	}
	return out
}

func mapNode(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mapScalar(m *yaml.Node, key string) (string, bool) {
	n := mapNode(m, key)
	if n == nil || n.Kind != yaml.ScalarNode {
		return "", false
	}
	return n.Value, true
}

func mapScalarWithLine(m *yaml.Node, key string) (string, int) {
	n := mapNode(m, key)
	if n == nil || n.Kind != yaml.ScalarNode {
		return "", 0
	}
	return n.Value, n.Line
}

func defaultNS(ns string) string {
	trimmed := strings.TrimSpace(ns)
	if trimmed == "" {
		return "default"
	}
	return trimmed
}

func isBuiltinClusterRole(name string) bool {
	if strings.HasPrefix(name, "system:") {
		return true
	}
	switch name {
	case "cluster-admin", "admin", "edit", "view":
		return true
	}
	return false
}

func matchesManifestRuleFile(rule ir.SemanticRuleSpec, relFile string, targetFilter map[string]bool) bool {
	if len(targetFilter) > 0 && !targetFilter[relFile] {
		return false
	}
	if len(rule.ExcludePaths) > 0 && check.MatchAnyGlob(rule.ExcludePaths, relFile) {
		return false
	}
	if len(rule.MatchPaths) == 0 {
		return true
	}
	return check.MatchAnyGlob(rule.MatchPaths, relFile)
}

func makeManifestDiag(rule ir.SemanticRuleSpec, file string, line int, symbol, msg string) report.Diagnostic {
	return report.Diagnostic{
		RuleID:       rule.ID,
		Severity:     rule.Severity,
		Phase:        rule.Phase,
		EvidenceKind: report.EvidenceDeterministicStatic,
		Language:     "manifest",
		Path:         file,
		Line:         line,
		Symbol:       symbol,
		Message:      msg,
		Rationale:    rule.Rationale,
		Remediation:  rule.Remediation,
	}
}
