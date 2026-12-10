package check_test

import (
	"testing"

	"github.com/norastack/invar/internal/invar/compiler"
	"github.com/norastack/invar/internal/invar/convention/check"
)

func TestLocateComponentRingAndIsFormalRing(t *testing.T) {
	arch := &compiler.ArchitectureMap{
		Spec: compiler.ArchitectureSpec{
			Components: []compiler.ComponentSpec{
				{
					Name: "policy",
					Root: "internal/policy",
					Rings: map[string]compiler.RingSpec{
						"domain": {
							Paths:        []string{"internal/policy/**"},
							ExcludePaths: []string{"internal/policy/legacy/**"},
							Purity:       "stdlib-only",
							Formal:       &compiler.FormalSpec{Engine: compiler.FormalEngineGo2Lean},
						},
						"adapters": {
							Paths:  []string{"internal/policy/adapter/**"},
							Purity: "unrestricted",
						},
					},
				},
			},
		},
	}

	if !check.IsFormalRing(arch, "internal/policy/domain", compiler.FormalEngineGo2Lean) {
		t.Fatalf("expected internal/policy/domain to be in opted-in formal ring")
	}
	if check.IsFormalRing(arch, "internal/policy/adapter/http", compiler.FormalEngineGo2Lean) {
		t.Fatalf("expected more specific adapters ring NOT to be opted in")
	}
	if check.IsFormalRing(arch, "internal/policy/legacy/old", compiler.FormalEngineGo2Lean) {
		t.Fatalf("expected excludePaths directory NOT to be opted in")
	}
	if check.IsFormalRing(arch, "internal/other", compiler.FormalEngineGo2Lean) {
		t.Fatalf("expected unrelated component NOT to be opted in")
	}
}

func TestLeanDirectiveAndTrustedCommentHelpers(t *testing.T) {
	cases := []struct {
		txt     string
		dir     bool
		trusted bool
	}{
		{"//lean:trusted", true, true},
		{"//lean:trusted because ffi", true, true},
		{"//lean:trusted\twhy", true, true},
		{"//lean:trusted: legacy", true, true},
		{"//lean:requires x > 0", true, false},
		{"//lean:ensures res >= 0", true, false},
		{"//lean:trusted_helper", true, false},
		{"// lean:trusted", false, false},
		{"// +kubebuilder:object:root=true", false, false},
	}
	for _, tc := range cases {
		if got := check.IsLeanDirectiveComment(tc.txt); got != tc.dir {
			t.Errorf("IsLeanDirectiveComment(%q) = %v, want %v", tc.txt, got, tc.dir)
		}
		if got := check.IsLeanTrustedComment(tc.txt); got != tc.trusted {
			t.Errorf("IsLeanTrustedComment(%q) = %v, want %v", tc.txt, got, tc.trusted)
		}
	}
}
