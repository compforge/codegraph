package module

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +spec=Keep the lexical inputs of receiver hints independently of the
// method lookup. A checked selection can still exclude every hint.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
func (r Rules) PrepareCalls(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	m := &g.CallInputs.Modules
	if m.Names == nil {
		m.Names = map[ir.ReceiverName]ir.ReceiverBinding{}
		m.Annotations = map[ir.SourceLocation][]ir.BindingTarget{}
		m.Shadowed = map[ir.SourceLocation]bool{}
	}
	binder := moduleBinder{ctx: ctx, files: g.Scope.Files, limit: limit, namespaces: &NamespaceIndex{g.Index, r.Policy}}
	for _, path := range paths {
		f := g.Scope.Files[path]
		for _, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !call.Imported && !call.Blocked && call.Receiver == "" {
				at := call.CalleeSpan()
				if _, state := f.Local(ir.Reference{Name: call.Name, Span: at, Kind: ir.CallTargetUse}); state == ir.Shadowed {
					m.Shadowed[ir.SourceLocation{Path: path, Span: at}] = true
				}
			}
			for _, hint := range call.Targets {
				if hint.Annotation.End > hint.Annotation.Start {
					at := ir.SourceLocation{Path: path, Span: hint.Annotation}
					if _, ok := m.Annotations[at]; !ok {
						var roots []ir.BindingTarget
						for _, typ := range g.Values.Read(ir.ExpressionKey{Path: path, Span: hint.Annotation}) {
							if typ.Symbol.Anchor.IsDeclaration() {
								roots = append(roots, ir.BindingTarget{Ref: typ.Symbol.Anchor, Confidence: typ.Confidence})
							}
						}
						m.Annotations[at] = roots
					}
					continue
				}
				key, ok := hint.ReceiverName(path, call.NameSpan)
				if !ok || hint.Basis == "lexical_receiver" {
					continue
				}
				if _, ok := m.Names[key]; ok {
					continue
				}
				var input ir.ReceiverBinding
				binder.lookupWidth = &input.LookupWidth
				binding, err := binder.resolveName(f, key.Name, key.Qualifier, key.Span, valueDeclarations)
				if err != nil && err != ir.ErrEdgeLimit {
					return err
				}
				input.Truncated = err != nil
				input.Targets = binding.Targets
				m.Names[key] = input
			}
		}
	}
	return ctx.Err()
}
