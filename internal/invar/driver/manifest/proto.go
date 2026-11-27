package manifest

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/LiangNing7/invar/internal/invar/compiler"
	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

var (
	protoSyntaxRe    = regexp.MustCompile(`(?m)^\s*syntax\s*=\s*"([^"]+)"\s*;`)
	protoPackageRe   = regexp.MustCompile(`(?m)^\s*package\s+([A-Za-z0-9_.]+)\s*;`)
	protoGoPackageRe = regexp.MustCompile(`(?m)^\s*option\s+go_package\s*=\s*"([^"]+)"\s*;`)
	protoImportRe    = regexp.MustCompile(`(?m)^\s*import\s+(?:(?:public|weak)\s+)?"([^"]+)"\s*;`)
	protoServiceRe   = regexp.MustCompile(`(?m)^\s*service\s+([A-Za-z_][A-Za-z0-9_]*)\s*\{`)
	protoRPCRe       = regexp.MustCompile(`(?m)^\s*rpc\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	protoHTTPAnnoRe  = regexp.MustCompile(`option\s*\(\s*google\.api\.http\s*\)`)
)

// parseProtoArtifact extracts lightweight structural metadata from a .proto file
// without external parser dependencies.
func parseProtoArtifact(relPath string, raw []byte) *ir.Artifact {
	cleaned := stripProtoComments(string(raw))

	meta := make(map[string]string)
	var syntaxVer, protoPkg, goPkg string

	if m := protoSyntaxRe.FindStringSubmatch(cleaned); len(m) == 2 {
		syntaxVer = strings.TrimSpace(m[1])
		meta["syntax"] = syntaxVer
	}
	if m := protoPackageRe.FindStringSubmatch(cleaned); len(m) == 2 {
		protoPkg = strings.TrimSpace(m[1])
		meta["package"] = protoPkg
	}
	if m := protoGoPackageRe.FindStringSubmatch(cleaned); len(m) == 2 {
		goPkg = strings.TrimSpace(m[1])
		meta["goPackage"] = goPkg
	}

	var imports []string
	for _, m := range protoImportRe.FindAllStringSubmatch(cleaned, -1) {
		if len(m) == 2 {
			imports = append(imports, strings.TrimSpace(m[1]))
		}
	}
	if len(imports) > 0 {
		meta["imports"] = strings.Join(imports, ",")
	}

	services, rpcs := extractProtoServicesAndRPCs(cleaned)
	if len(services) > 0 {
		meta["services"] = strings.Join(services, ",")
	}
	if len(rpcs) > 0 {
		meta["rpcs"] = strings.Join(rpcs, ",")
	}
	if protoHTTPAnnoRe.MatchString(cleaned) {
		meta["hasHTTPAnnotations"] = "true"
	}

	return &ir.Artifact{
		Path:         relPath,
		Kind:         "protobuf",
		APIGroup:     protoPkg,
		APIVersion:   syntaxVer,
		ResourceKind: strings.Join(services, ","),
		Metadata:     meta,
	}
}

func stripProtoComments(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	inString := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < len(src); i++ {
		ch := src[i]
		if inLineComment {
			if ch == '\n' {
				inLineComment = false
				out.WriteByte('\n')
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < len(src) && src[i+1] == '/' {
				inBlockComment = false
				i++
				continue
			}
			if ch == '\n' {
				out.WriteByte('\n')
			}
			continue
		}
		if inString {
			out.WriteByte(ch)
			if ch == '\\' && i+1 < len(src) {
				i++
				out.WriteByte(src[i])
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			out.WriteByte(ch)
			continue
		}
		if ch == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				inLineComment = true
				i++
				continue
			}
			if src[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
		}
		out.WriteByte(ch)
	}
	return out.String()
}

func extractProtoServicesAndRPCs(cleaned string) ([]string, []string) {
	var services []string
	var rpcs []string

	matches := protoServiceRe.FindAllStringSubmatchIndex(cleaned, -1)
	for _, loc := range matches {
		svcName := cleaned[loc[2]:loc[3]]
		services = append(services, svcName)

		braceStart := strings.IndexByte(cleaned[loc[0]:], '{')
		if braceStart < 0 {
			continue
		}
		pos := loc[0] + braceStart
		depth := 0
		end := len(cleaned)
		for i := pos; i < len(cleaned); i++ {
			switch cleaned[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					end = i
					i = len(cleaned)
				}
			}
		}
		body := cleaned[pos:end]
		for _, rm := range protoRPCRe.FindAllStringSubmatch(body, -1) {
			if len(rm) == 2 {
				rpcs = append(rpcs, svcName+"."+rm[1])
			}
		}
	}
	return services, rpcs
}

func evalProtoContract(rootDir string, pg *ir.ProjectGraph, rule ir.SemanticRuleSpec, targetFilter map[string]bool) []report.Diagnostic {
	excludeNames := make(map[string]bool)
	for _, name := range compiler.StringSliceFromAny(rule.Params["excludeNames"]) {
		excludeNames[name] = true
	}

	requireProto3 := boolParam(rule.Params, "requireProto3", true)
	requireGoPkg := boolParam(rule.Params, "requireGoPackage", true)
	requireCompanions := boolParam(rule.Params, "requireCompanions", rule.Phase == report.PhaseCompletion)
	requireGRPCCompanion := boolParam(rule.Params, "requireGRPCCompanion", true)
	requireHTTPCompanion := boolParam(rule.Params, "requireHTTPCompanion", false)

	var diags []report.Diagnostic
	for relPath, art := range pg.Artifacts {
		if art.Kind != "protobuf" {
			continue
		}
		if excludeNames[path.Base(relPath)] {
			continue
		}
		if !matchesManifestRuleFile(rule, relPath, targetFilter) {
			continue
		}

		syntaxVer := art.Metadata["syntax"]
		if requireProto3 && syntaxVer != "proto3" {
			diags = append(diags, makeManifestDiag(rule, relPath, 1, "proto:syntax",
				fmt.Sprintf("Protobuf file %q must declare syntax = \"proto3\" (got %q)", relPath, syntaxVer)))
		}
		if requireGoPkg && strings.TrimSpace(art.Metadata["goPackage"]) == "" {
			diags = append(diags, makeManifestDiag(rule, relPath, 1, "proto:go_package",
				fmt.Sprintf("Protobuf file %q must declare option go_package for deterministic Go codegen", relPath)))
		}

		if requireCompanions {
			stem := strings.TrimSuffix(relPath, ".proto")
			pbRel := stem + ".pb.go"
			if !fileExists(rootDir, pbRel) {
				diags = append(diags, makeManifestDiag(rule, relPath, 1, "proto:companion:"+pbRel,
					fmt.Sprintf("Protobuf file %q is missing generated Go binding %q", relPath, pbRel)))
			}
			if requireGRPCCompanion && strings.TrimSpace(art.Metadata["services"]) != "" {
				grpcRel := stem + "_grpc.pb.go"
				if !fileExists(rootDir, grpcRel) {
					diags = append(diags, makeManifestDiag(rule, relPath, 1, "proto:companion:"+grpcRel,
						fmt.Sprintf("Protobuf service file %q declares service %q but is missing generated gRPC binding %q",
							relPath, art.Metadata["services"], grpcRel)))
				}
			}
			if requireHTTPCompanion && art.Metadata["hasHTTPAnnotations"] == "true" {
				httpRel := stem + "_http.pb.go"
				if !fileExists(rootDir, httpRel) {
					diags = append(diags, makeManifestDiag(rule, relPath, 1, "proto:companion:"+httpRel,
						fmt.Sprintf("Protobuf HTTP-annotated file %q is missing generated Kratos HTTP binding %q",
							relPath, httpRel)))
				}
			}
		}
	}
	return diags
}

func boolParam(params map[string]any, key string, defaultVal bool) bool {
	if params == nil {
		return defaultVal
	}
	v, ok := params[key]
	if !ok {
		return defaultVal
	}
	b, ok := v.(bool)
	if !ok {
		return defaultVal
	}
	return b
}

func fileExists(rootDir, relSlash string) bool {
	_, err := os.Stat(filepath.Join(rootDir, filepath.FromSlash(relSlash)))
	return err == nil
}
