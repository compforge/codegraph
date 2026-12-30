package codegraph

import (
	"context"
	"io"

	"github.com/compforge/codegraph/internal/engine"
)

// SemanticIR is the immutable result of analyzing one snapshot, before node
// selection. It can be encoded or published repeatedly, including concurrently.
type SemanticIR = engine.SemanticIR

// ResolvedUse is a successful semantic use before publication filtering.
// Origin can identify a builtin or external boundary without a local target.
type ResolvedUse = engine.ResolvedUse

// Compile analyzes the same explicit batch as Analyze and stops before selection.
func Compile(ctx context.Context, snapshot string, documents []Document, opts Options) (*SemanticIR, error) {
	return engine.Compile(ctx, snapshot, documents, opts)
}

// DecodeSemanticIR reads one complete, trusted artifact from the same format
// version. It does not access the workspace or invoke language adapters.
func DecodeSemanticIR(ctx context.Context, r io.Reader) (*SemanticIR, error) {
	return engine.DecodeSemanticIR(ctx, r)
}

// WriteSemanticCheckpoint prepares O1 or O2 inputs for call resolution and writes
// a trusted, source-bearing checkpoint. Discard partial output on error.
func WriteSemanticCheckpoint(ctx context.Context, w io.Writer, snapshot string, documents []Document, opts Options) error {
	return engine.WriteSemanticCheckpoint(ctx, w, snapshot, documents, opts)
}

// ResumeSemanticIR finishes one trusted checkpoint without reading workspace
// files or invoking language adapters. Encode the result for later publication.
func ResumeSemanticIR(ctx context.Context, r io.Reader) (*SemanticIR, error) {
	return engine.ResumeSemanticIR(ctx, r)
}

type CompilerDebug = engine.CompilerDebug

// WithCompilerDebug enables phase verification and diagnostic output for
// builds, compilation and checkpoint operations using the returned context.
// Output includes source identifiers and paths. Use a separate writer per
// concurrent compilation or share a synchronized writer.
func WithCompilerDebug(ctx context.Context, opts CompilerDebug) context.Context {
	return engine.WithCompilerDebug(ctx, opts)
}
