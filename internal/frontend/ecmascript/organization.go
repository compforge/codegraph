package ecmascript

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

// A file module identifies a supplied source unit. It does not assert runtime
// loader mode, global-script sharing, or dependency configuration.
func (Adapter) Organize(ctx context.Context, scope ir.AnalysisScope) (ir.Organization, error) {
	result := ir.Organization{Roots: map[string]ir.Ref{}}
	for _, p := range scope.Names {
		if err := ctx.Err(); err != nil {
			return ir.Organization{}, err
		}
		f := scope.Files[p]
		name := strings.TrimSuffix(path.Base(p), path.Ext(p))
		key := ir.NamespaceKey{Language: f.Language, Kind: "Module", Anchor: p, Name: name}
		module := key.Entity(strings.TrimSuffix(p, path.Ext(p)))
		result.Entities = append(result.Entities, module)
		result.Roots[p] = module.Ref
		result.Edges = append(result.Edges, ir.Edge{Source: ir.DocumentRef(p), Target: module.Ref, Kind: "declares", Confidence: "exact", Basis: "source_namespace", Path: p, Span: ir.Span{End: len(f.Source)}})
	}
	return result, nil
}
