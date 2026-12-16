package module

import "github.com/compforge/codegraph/internal/semantic"

type Ref = semantic.Ref
type Edge = semantic.Edge
type Issue = semantic.Gap
type bindingTarget = semantic.BindingTarget

var ErrEdgeLimit = semantic.ErrEdgeLimit

func uniqueBindingTargets(t []bindingTarget) []bindingTarget { return semantic.UniqueBindingTargets(t) }
func enclosingDeclaration(f semantic.Facts, s semantic.Span) int {
	return semantic.EnclosingDeclaration(f, s)
}

type methodIndex struct {
	namespaces *NamespaceIndex
	shared     *semantic.TypeHierarchy
	read       semantic.ReadType
}
