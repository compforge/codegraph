package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis"
)

type Binder struct {
	Policy Policy
	// ResolveMethods uses the same inherited lookup as calls once all type bindings are available.
	ResolveMethods func(context.Context, *analysis.Index, *analysis.MethodIndex, []Edge, int) ([]Edge, error)
}
type session struct {
	scope    analysis.BuildScope
	binder   Binder
	heritage []Edge
	methods  *methodIndex
}

func (b Binder) Bind(ctx context.Context, scope analysis.BuildScope, index *analysis.Index, limit int) (analysis.BindResult, error) {
	methods := &methodIndex{namespaces: &NamespaceIndex{index, b.Policy}, names: scope.Names}
	edges, issues, err := resolveTypeRelations(ctx, scope.Files, scope.Names, scope.Module, methods.namespaces, limit)
	if err != nil {
		return analysis.BindResult{}, err
	}
	heritage := edges
	for _, p := range scope.Names {
		found, gaps, err := bindImports(ctx, scope.Files[p], scope.Files, methods, limit-len(edges))
		if err != nil {
			return analysis.BindResult{}, err
		}
		edges = append(edges, found...)
		items, err := sourceItemEdges(ctx, scope.Files[p], methods.namespaces, limit-len(edges))
		if err != nil {
			return analysis.BindResult{}, err
		}
		edges = append(edges, items...)
		issues = append(issues, gaps...)
	}
	s := session{scope: scope, binder: b, heritage: heritage}
	return analysis.BindResult{Edges: edges, Issues: issues, Contracts: s.contracts, Passes: map[analysis.Phase]analysis.Pass{
		analysis.References: s.references,
		analysis.Calls:      s.calls,
	}}, nil
}
func (s *session) contracts(ctx context.Context, g *analysis.SemanticGraph, limit int) ([]Edge, error) {
	index := g.Index
	if s.binder.ResolveMethods == nil || len(s.heritage) == 0 {
		return nil, nil
	}
	return s.binder.ResolveMethods(ctx, index, analysis.NewMethodIndex(index), s.heritage, limit)
}

func (s *session) references(ctx context.Context, result *analysis.SemanticGraph, limit int) error {
	index := result.Index
	s.methods = &methodIndex{&NamespaceIndex{index, s.binder.Policy}, s.scope.Names, analysis.NewMethodIndex(index), result.Types}
	return resolveReferences(ctx, result, s.scope.Files, s.scope.Names, s.methods, limit)
}
