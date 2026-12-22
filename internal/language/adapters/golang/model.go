package golang

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
)

type Ref = ir.Ref
type Edge = ir.Edge
type Gap = ir.Gap
type bindingTarget = ir.BindingTarget

var ErrEdgeLimit = ir.ErrEdgeLimit

func uniqueBindingTargets(t []bindingTarget) []bindingTarget { return ir.UniqueBindingTargets(t) }

type methodIndex struct {
	graph      *ir.Graph
	namespaces *NamespaceIndex

	read        inference.ReadType
	addressable map[*GoType]*GoType
	parameters  map[ir.SourceLocation]ir.TypeParameter
}

func (m *methodIndex) lookup(ctx context.Context, roots []Ref, name string, includeTests bool, limit int) ([]ir.MethodTarget, error) {
	bindings := make([]ir.BindingTarget, 0, len(roots))
	for _, root := range roots {
		bindings = append(bindings, ir.BindingTarget{Ref: root, Confidence: ir.Constrained})
	}
	return m.graph.Hierarchy.Lookup(ctx, bindings, name, func(r Ref) bool { return includeTests || !strings.HasSuffix(r.Path, "_test.go") }, limit)
}

func methodsFor(g *ir.Graph) *methodIndex {
	return &methodIndex{graph: g, namespaces: &NamespaceIndex{Index: g.Index, names: g.Names}, read: g.Values.Read}
}
