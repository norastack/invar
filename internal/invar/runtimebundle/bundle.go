// Package runtimebundle wires built-in PatternPacks, ConventionCards, and Verifiers
// into a ready-to-use Engine instance.
package runtimebundle

import (
	"github.com/norastack/invar/conventions"
	"github.com/norastack/invar/internal/invar/verifier"
	"github.com/norastack/invar/packs"
	"github.com/norastack/invar/pkg/engine"
)

// NewDefaultEngine constructs an Engine configured with embedded packs, cards, and verifiers.
func NewDefaultEngine() *engine.Engine {
	builtinPacks, _, _ := packs.LoadBuiltin()
	builtinCards, _ := conventions.LoadBuiltin()
	return engine.New(engine.Options{
		BuiltinPacks:             builtinPacks,
		BuiltinCards:             builtinCards,
		RunVerifiers:             verifier.Run,
		RunVerifiersWithEvidence: verifier.RunWithEvidence,
	})
}
