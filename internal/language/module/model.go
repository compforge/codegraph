package module

import "github.com/compforge/codegraph/internal/analysis"

type Ref = analysis.Ref
type Edge = analysis.Edge
type Issue = analysis.Gap
type bindingTarget = analysis.BindingTarget

var ErrEdgeLimit = analysis.ErrEdgeLimit

func uniqueBindingTargets(t []bindingTarget) []bindingTarget { return analysis.UniqueBindingTargets(t) }
func enclosingDeclaration(f analysis.Facts, s analysis.Span) int {
	return analysis.EnclosingDeclaration(f, s)
}

type methodIndex struct {
	namespaces *NamespaceIndex
	names      []string
	shared     *analysis.MethodIndex
	types      *analysis.TypeFlow
}
