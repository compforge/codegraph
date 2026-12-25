// Package frontend extracts reusable facts from individual snapshot documents.
package frontend

import (
	"context"
	"fmt"
	"time"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language"
)

// DocumentOnly records source locations for a document without parsing it.
func DocumentOnly(name string, source []byte) ir.Facts {
	return ir.Facts{Path: name, Source: source, LineStarts: ir.LineStarts(source)}
}

// Extract delegates parsing and lowering to the selected frontend. Language
// detection is registry-driven; language-specific binding rules never leak into
// the graph model or the batch publication path.
//
// +spec=`Parsing observes caller cancellation and the per-document timeout; incomplete syntax trees are rejected.`
// +why=`The parse budget ends before fact extraction, which continues under the caller context.`
func Extract(ctx context.Context, name string, source []byte, timeout time.Duration) (ir.Facts, error) {
	f := DocumentOnly(name, source)
	if err := ctx.Err(); err != nil {
		return f, err
	}
	f.Language = language.Detect(name)
	if f.Language == "" {
		return f, fmt.Errorf("no language adapter for %s", name)
	}
	return language.Lookup(f.Language).Extractor(ctx, f, timeout)
}
