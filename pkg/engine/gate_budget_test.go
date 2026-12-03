package engine

import (
	"testing"
	"time"
)

func TestVerifierGateWaitBudget(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want time.Duration
	}{
		{
			name: "default wait budget",
			env:  map[string]string{},
			want: 300 * time.Second,
		},
		{
			name: "disabled on CI",
			env:  map[string]string{"CI": "true"},
			want: 0,
		},
		{
			name: "disabled via GO_TEST_GUARD=off",
			env:  map[string]string{"GO_TEST_GUARD": "off"},
			want: 0,
		},
		{
			name: "custom integer seconds",
			env:  map[string]string{"GO_TEST_WAIT_TIMEOUT": "120"},
			want: 120 * time.Second,
		},
		{
			name: "custom go duration",
			env:  map[string]string{"GO_TEST_WAIT_TIMEOUT": "2m30s"},
			want: 150 * time.Second,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := verifierGateWaitBudget(func(k string) string { return tc.env[k] })
			if got != tc.want {
				t.Fatalf("verifierGateWaitBudget(%v) = %s, want %s", tc.env, got, tc.want)
			}
		})
	}
}
