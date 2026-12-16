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
	namespaces *NamespaceIndex
	shared     *semantic.TypeHierarchy

	read        semantic.ReadType
	addressable map[*GoType]*GoType
}

func (m *methodIndex) lookup(ctx context.Context, roots []Ref, name string, includeTests bool, limit int) ([]semantic.MethodTarget, error) {
	bindings := make([]semantic.BindingTarget, 0, len(roots))
	for _, root := range roots {
		bindings = append(bindings, semantic.BindingTarget{Ref: root, Confidence: semantic.Constrained})
	}
	return m.shared.Lookup(ctx, bindings, name, func(r Ref) bool { return includeTests || !strings.HasSuffix(r.Path, "_test.go") }, limit)
}

func methodsFor(g *semantic.Graph) *methodIndex {
	return &methodIndex{namespaces: &NamespaceIndex{Index: g.Index}, shared: g.Hierarchy, read: g.Values.Read}
}
