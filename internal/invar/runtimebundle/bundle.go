// Package runtimebundle wires built-in PatternPacks, ConventionCards, and Verifiers
// into a ready-to-use Engine instance.
package runtimebundle

import (
	"github.com/LiangNing7/invar/conventions"
	"github.com/LiangNing7/invar/internal/invar/verifier"
	"github.com/LiangNing7/invar/packs"
	"github.com/LiangNing7/invar/pkg/engine"
)

// NewDefaultEngine constructs an Engine configured with embedded packs, cards, and verifiers.
func NewDefaultEngine() *engine.Engine {
	builtinPacks, _, _ := packs.LoadBuiltin()
	builtinCards, _ := conventions.LoadBuiltin()
	return engine.New(engine.Options{
		BuiltinPacks: builtinPacks,
		BuiltinCards: builtinCards,
		RunVerifiers: verifier.Run,
	})
}
