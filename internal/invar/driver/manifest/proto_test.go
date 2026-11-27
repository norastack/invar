package manifest_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/LiangNing7/invar/internal/invar/driver/manifest"
	"github.com/LiangNing7/invar/pkg/ir"
	"github.com/LiangNing7/invar/pkg/report"
)

func TestManifestProtoParserAndContractAnalyzer(t *testing.T) {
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

	// Clean service proto with both .pb.go and _grpc.pb.go companions
	write("pkg/api/order/v1/order.proto", `// Order service contract
syntax = "proto3";

package order.v1;

import "google/protobuf/timestamp.proto";

option go_package = "example.com/app/pkg/api/order/v1;v1";

/*
service CommentedOut {
  rpc Ignored(Req) returns (Resp);
}
*/
service OrderService {
  rpc CreateOrder(CreateOrderRequest) returns (CreateOrderResponse);
  rpc GetOrder(GetOrderRequest) returns (GetOrderResponse);
}
`)
	write("pkg/api/order/v1/order.pb.go", "package v1\n")
	write("pkg/api/order/v1/order_grpc.pb.go", "package v1\n")

	// Message-only proto with .pb.go companion (no _grpc.pb.go required)
	write("pkg/api/order/v1/common.proto", `syntax = "proto3";
package order.v1;
option go_package = "example.com/app/pkg/api/order/v1;v1";
message PageInfo { int32 limit = 1; }
`)
	write("pkg/api/order/v1/common.pb.go", "package v1\n")

	// Broken service proto missing go_package and missing generated bindings
	write("pkg/api/order/v1/invoice.proto", `syntax = "proto3";
package order.v1;
service InvoiceService {
  rpc CreateInvoice(CreateInvoiceRequest) returns (CreateInvoiceResponse);
}
`)

	drv := manifest.New()
	ctx := context.Background()
	pg, err := drv.BuildGraph(ctx, ir.BuildOptions{
		RootDir: tmp,
		Include: []string{"pkg/api/**/*.proto"},
	})
	if err != nil {
		t.Fatalf("BuildGraph: %v", err)
	}

	orderArt := pg.Artifacts["pkg/api/order/v1/order.proto"]
	if orderArt == nil {
		t.Fatal("expected order.proto artifact")
	}
	if orderArt.APIGroup != "order.v1" || orderArt.APIVersion != "proto3" {
		t.Fatalf("unexpected proto artifact header: %+v", orderArt)
	}
	if orderArt.Metadata["services"] != "OrderService" {
		t.Fatalf("expected services=OrderService (ignoring commented service), got %q", orderArt.Metadata["services"])
	}
	if orderArt.Metadata["rpcs"] != "OrderService.CreateOrder,OrderService.GetOrder" {
		t.Fatalf("unexpected rpcs: %q", orderArt.Metadata["rpcs"])
	}

	diags, err := drv.RunSemanticChecks(ctx, ir.SemanticCheckRequest{
		RootDir: tmp,
		Graph:   pg,
		Rules: []ir.SemanticRuleSpec{
			{
				ID:         "PACK-GRPC-PROTO-CONTRACT",
				Severity:   report.SeverityError,
				Phase:      report.PhaseCompletion,
				Analyzer:   "manifest.proto-contract",
				MatchPaths: []string{"pkg/api/**/*.proto"},
			},
		},
	})
	if err != nil {
		t.Fatalf("RunSemanticChecks: %v", err)
	}

	for _, d := range diags {
		if d.Path != "pkg/api/order/v1/invoice.proto" {
			t.Fatalf("unexpected diagnostic on clean proto: %+v", d)
		}
	}
	// Expect 3 diagnostics on invoice.proto: missing go_package, missing .pb.go, missing _grpc.pb.go
	if len(diags) != 3 {
		t.Fatalf("expected 3 diagnostics for invoice.proto, got %d: %+v", len(diags), diags)
	}
}

func TestManifestProtoHTTPCompanionAnalyzer(t *testing.T) {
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

	// Clean Kratos HTTP-annotated proto with .pb.go, _grpc.pb.go, and _http.pb.go
	write("pkg/api/ksvc/v1/order.proto", `syntax = "proto3";
package ksvc.v1;
import "google/api/annotations.proto";
option go_package = "example.com/app/pkg/api/ksvc/v1;v1";
service OrderService {
  rpc CreateOrder(CreateOrderRequest) returns (CreateOrderResponse) {
    option (google.api.http) = {
      post: "/v1/orders"
      body: "*"
    };
  }
}
`)
	write("pkg/api/ksvc/v1/order.pb.go", "package v1\n")
	write("pkg/api/ksvc/v1/order_grpc.pb.go", "package v1\n")
	write("pkg/api/ksvc/v1/order_http.pb.go", "package v1\n")

	// Missing _http.pb.go on HTTP-annotated proto
	write("pkg/api/ksvc/v1/invoice.proto", `syntax = "proto3";
package ksvc.v1;
import "google/api/annotations.proto";
option go_package = "example.com/app/pkg/api/ksvc/v1;v1";
service InvoiceService {
  rpc GetInvoice(GetInvoiceRequest) returns (GetInvoiceResponse) {
    option (google.api.http) = { get: "/v1/invoices/{id}" };
  }
}
`)
	write("pkg/api/ksvc/v1/invoice.pb.go", "package v1\n")
	write("pkg/api/ksvc/v1/invoice_grpc.pb.go", "package v1\n")

	// Pure gRPC proto (no google.api.http annotation) should NOT require _http.pb.go
	write("pkg/api/ksvc/v1/internal.proto", `syntax = "proto3";
package ksvc.v1;
option go_package = "example.com/app/pkg/api/ksvc/v1;v1";
service InternalService {
  rpc Ping(PingRequest) returns (PingResponse);
}
`)
	write("pkg/api/ksvc/v1/internal.pb.go", "package v1\n")
	write("pkg/api/ksvc/v1/internal_grpc.pb.go", "package v1\n")

	drv := manifest.New()
	ctx := context.Background()
	pg, err := drv.BuildGraph(ctx, ir.BuildOptions{
		RootDir: tmp,
		Include: []string{"pkg/api/**/*.proto"},
	})
	if err != nil {
		t.Fatalf("BuildGraph: %v", err)
	}
	if pg.Artifacts["pkg/api/ksvc/v1/order.proto"].Metadata["hasHTTPAnnotations"] != "true" {
		t.Fatal("expected hasHTTPAnnotations=true on order.proto")
	}
	if pg.Artifacts["pkg/api/ksvc/v1/internal.proto"].Metadata["hasHTTPAnnotations"] != "" {
		t.Fatal("expected no hasHTTPAnnotations on pure gRPC proto")
	}

	diags, err := drv.RunSemanticChecks(ctx, ir.SemanticCheckRequest{
		RootDir: tmp,
		Graph:   pg,
		Rules: []ir.SemanticRuleSpec{
			{
				ID:         "PACK-KRATOS-PROTO-COMPANIONS",
				Severity:   report.SeverityError,
				Phase:      report.PhaseCompletion,
				Analyzer:   "manifest.proto-contract",
				MatchPaths: []string{"pkg/api/**/*.proto"},
				Params: map[string]any{
					"requireCompanions":    true,
					"requireGRPCCompanion": true,
					"requireHTTPCompanion": true,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("RunSemanticChecks: %v", err)
	}
	if len(diags) != 1 || diags[0].Path != "pkg/api/ksvc/v1/invoice.proto" {
		t.Fatalf("expected exactly 1 diagnostic for missing invoice_http.pb.go, got %d: %+v", len(diags), diags)
	}
}
