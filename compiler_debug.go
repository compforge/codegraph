package codegraph

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/pkg"
)

type CompilerDebug = pkg.CompilerDebug

// WithCompilerDebug enables phase verification and diagnostic output for
// builds, compilation and checkpoint operations using the returned context.
// Output includes source identifiers and paths. Use a separate writer per
// concurrent compilation or share a synchronized writer.
// +link=component://docs/compiler/pipeline.md#阶段验证与调试
func WithCompilerDebug(ctx context.Context, opts CompilerDebug) context.Context {
	return pipeline.WithDebug(ctx, opts)
}
