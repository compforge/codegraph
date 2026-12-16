package golang

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
)

type Ref = analysis.Ref
type Edge = analysis.Edge
type Gap = analysis.Gap
type bindingTarget = analysis.BindingTarget

var ErrEdgeLimit = analysis.ErrEdgeLimit

func uniqueBindingTargets(t []bindingTarget) []bindingTarget { return analysis.UniqueBindingTargets(t) }

type methodIndex struct {
	namespaces  *NamespaceIndex
	shared      *analysis.TypeHierarchy
	types       *analysis.TypeFlow
	read        analysis.ReadType
	addressable map[*GoType]*GoType
}

func (m *methodIndex) lookup(ctx context.Context, roots []Ref, name string, includeTests bool, limit int) ([]analysis.MethodTarget, error) {
	bindings := make([]analysis.BindingTarget, 0, len(roots))
	for _, root := range roots {
		bindings = append(bindings, analysis.BindingTarget{Ref: root, Confidence: analysis.Constrained})
	}
	return m.shared.Lookup(ctx, bindings, name, func(r Ref) bool { return includeTests || !strings.HasSuffix(r.Path, "_test.go") }, limit)
}
