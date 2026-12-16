package golang

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/semantic"
)

type Ref = semantic.Ref
type Edge = semantic.Edge
type Gap = semantic.Gap
type bindingTarget = semantic.BindingTarget

var ErrEdgeLimit = semantic.ErrEdgeLimit

func uniqueBindingTargets(t []bindingTarget) []bindingTarget { return semantic.UniqueBindingTargets(t) }

type methodIndex struct {
	graph      *semantic.Graph
	namespaces *NamespaceIndex

	read        semantic.ReadType
	addressable map[*GoType]*GoType
}

func (m *methodIndex) lookup(ctx context.Context, roots []Ref, name string, includeTests bool, limit int) ([]semantic.MethodTarget, error) {
	bindings := make([]semantic.BindingTarget, 0, len(roots))
	for _, root := range roots {
		bindings = append(bindings, semantic.BindingTarget{Ref: root, Confidence: semantic.Constrained})
	}
	return m.graph.Hierarchy.Lookup(ctx, bindings, name, func(r Ref) bool { return includeTests || !strings.HasSuffix(r.Path, "_test.go") }, limit)
}

func methodsFor(g *semantic.Graph) *methodIndex {
	return &methodIndex{graph: g, namespaces: &NamespaceIndex{Index: g.Index}, read: g.Values.Read}
}
