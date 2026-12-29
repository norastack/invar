// Package runtimebundle wires built-in PatternPacks, ConventionCards, and Verifiers
// into a ready-to-use Engine instance.
package runtimebundle

import (
	"errors"
	"sync"

	"github.com/norastack/invar/conventions"
	"github.com/norastack/invar/internal/invar/verifier"
	"github.com/norastack/invar/packs"
	"github.com/norastack/invar/pkg/engine"
)

// Only immutable embedded assets are shared across requests. Workspace
// snapshots, user overrides and trusted policies are resolved on each call.
var embedded = sync.OnceValue(func() engine.Options {
	builtinPacks, builtinFS, packErr := packs.LoadBuiltin()
	builtinCards, cardErr := conventions.LoadBuiltin()
	return engine.Options{
		AssetError:               errors.Join(packErr, cardErr),
		BuiltinFS:                builtinFS,
		Generic:                  genericAssets,
		BuiltinPacks:             builtinPacks,
		BuiltinCards:             builtinCards,
		RunVerifiers:             verifier.Run,
		RunVerifiersWithEvidence: verifier.RunWithEvidence,
	}
})

// NewDefaultEngine constructs an Engine configured with embedded packs, cards, and verifiers.
func NewDefaultEngine() *engine.Engine { return engine.New(embedded()) }
