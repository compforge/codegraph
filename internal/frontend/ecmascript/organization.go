package ecmascript

import (
	"context"
	"encoding/json"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// A file module identifies a supplied source unit. It does not assert runtime
// loader mode, global-script sharing, or dependency configuration.
func (Adapter) Organize(ctx context.Context, scope ir.BuildScope) (ir.Organization, error) {
	result := ir.Organization{Roots: map[string]ir.Ref{}}
	for _, p := range scope.Names {
		if err := ctx.Err(); err != nil {
			return ir.Organization{}, err
		}
		f := scope.Files[p]
		name := strings.TrimSuffix(path.Base(p), path.Ext(p))
		key, _ := json.Marshal([]string{f.Language, "Module", p, name})
		ref := ir.SyntheticRef(string(key))
		result.Entities = append(result.Entities, ir.Entity{Ref: ref, Kind: "Module", Name: name, QualifiedName: strings.TrimSuffix(p, path.Ext(p)), Language: f.Language})
		result.Roots[p] = ref
		result.Edges = append(result.Edges, ir.Edge{Source: ir.DocumentRef(p), Target: ref, Kind: "declares", Confidence: "exact", Basis: "source_namespace", Path: p, Span: ir.Span{End: len(f.Source)}})
	}
	return result, nil
}
