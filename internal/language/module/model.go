package module

import "github.com/compforge/codegraph/internal/ir"

type Ref = ir.Ref
type Edge = ir.Edge
type Issue = ir.Gap
type bindingTarget = ir.BindingTarget

var ErrEdgeLimit = ir.ErrEdgeLimit

func uniqueBindingTargets(t []bindingTarget) []bindingTarget { return ir.UniqueBindingTargets(t) }
