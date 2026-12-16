package ecmascript

import (
	"context"
	"encoding/json"
	"github.com/compforge/codegraph/internal/semantic"
	"path"
	"strings"
)

// A file module identifies a supplied source unit. It does not assert runtime
// loader mode, global-script sharing, or dependency configuration.
func (Adapter) Organize(ctx context.Context, scope semantic.BuildScope) (semantic.Organization, error) {
	result := semantic.Organization{Roots: map[string]semantic.Ref{}}
	for _, p := range scope.Names {
		if err := ctx.Err(); err != nil {
			return semantic.Organization{}, err
		}
		f := scope.Files[p]
		name := strings.TrimSuffix(path.Base(p), path.Ext(p))
		key, _ := json.Marshal([]string{f.Language, "Module", p, name})
		ref := semantic.SyntheticRef(string(key))
		result.Entities = append(result.Entities, semantic.Entity{Ref: ref, Kind: "Module", Name: name, QualifiedName: strings.TrimSuffix(p, path.Ext(p)), Language: f.Language})
		result.Roots[p] = ref
		result.Edges = append(result.Edges, semantic.Edge{Source: semantic.DocumentRef(p), Target: ref, Kind: "declares", Confidence: "exact", Basis: "source_namespace", Path: p, Span: semantic.Span{End: len(f.Source)}})
	}
	return result, nil
}
