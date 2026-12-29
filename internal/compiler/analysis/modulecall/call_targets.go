package modulecall

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/binding"
	"github.com/compforge/codegraph/internal/ir"
)

func receiverHints(ctx context.Context, g *ir.Graph, call ir.CallOperand, hints *binding.CallHints) error {
	files := g.Scope.Files
	f := files[call.Path]
	for _, hint := range call.Targets {
		if err := ctx.Err(); err != nil {
			return err
		}
		ceiling := ir.Constrained
		if hint.Kind == "method" && hint.ReceiverType == "" {
			ceiling = ir.Speculative
		}
		offer := func(t ir.MethodTarget) error {
			if t.IsDeclaration() && files[t.Path].Declarations[t.Declaration].Accessor != "" {
				return nil
			}
			return hints.Add(t, hint.Basis, ceiling)
		}
		var roots []ir.BindingTarget
		if hint.Annotation.End > hint.Annotation.Start {
			roots = g.Resolution.Inputs.Modules.Annotations[ir.SourceLocation{Path: f.Path, Span: hint.Annotation}]
		} else if key, ok := hint.ReceiverName(f.Path, call.NameSpan); ok {
			if hint.Basis == "lexical_receiver" {
				for owner := call.Owner; owner >= 0; owner = f.Declarations[owner].Parent {
					d := f.Declarations[owner]
					if d.Kind == "class" && d.Name == key.Name {
						roots = []ir.BindingTarget{{Ref: ir.SourceRef(f.Path, owner), Confidence: ir.Exact}}
						break
					}
				}
			} else {
				b := g.Resolution.Inputs.Modules.Names[key]
				if b.LookupWidth > hints.Remaining() || b.Truncated {
					return ir.ErrEdgeLimit
				}
				roots = b.Targets
			}
		}
		var classes []ir.BindingTarget
		for _, t := range roots {
			if t.IsDeclaration() && files[t.Path].Declarations[t.Declaration].Kind == "class" {
				classes = append(classes, t)
			}
		}
		if hint.Kind == "constructor" {
			for _, class := range classes {
				// +spec=Only a unique constructor body can refine the class target.
				// +link=component://docs/frontend/typescript.md#构造器
				target, basis := class, hint.Basis
				if ctors := g.Index.Constructors(class.Ref); len(ctors) == 1 {
					target.Ref, basis = ctors[0], "constructor_implementation"
				}
				if err := hints.Add(ir.MethodTarget{BindingTarget: target}, basis, ceiling); err != nil {
					return err
				}
			}
		} else if len(classes) > 0 {
			// A lexical this in a static member denotes the class. Other
			// receiver hints describe instances (annotations or new).
			static := hint.Basis == "lexical_receiver" && call.Owner >= 0 && binding.IsStatic(f, f.Declarations[call.Owner])
			found, err := g.Resolution.Hierarchy.Lookup(ctx, classes, hint.Name, func(r ir.Ref) bool {
				target := files[r.Path]
				return binding.IsStatic(target, target.Declarations[r.Declaration]) == static
			}, hints.Remaining())
			if err != nil {
				return err
			}
			for _, target := range found {
				if err := offer(target); err != nil {
					return err
				}
			}
		} else if hint.Basis == "method_name" {
			// +spec=A bound member identifies what is read, even when its
			// implementation is unknown. Spelling alone cannot supply a body.
			// +link=component://docs/compiler/pipeline.md#调用解析的证据
			if call.Callee != nil && len(call.Callee.Targets) > 0 {
				continue
			}
			for i, d := range f.Declarations {
				// A signature or an unrelated object literal cannot supply
				// an implementation by spelling alone.
				if d.Kind == "method" && d.Name == hint.Name && d.Parent >= 0 && f.Declarations[d.Parent].Kind == "class" && !binding.IsStatic(f, d) {
					ref := ir.SourceRef(f.Path, i)
					if g.Index.IsOverloadSignature(ref) {
						continue
					}
					target := ir.MethodTarget{BindingTarget: ir.BindingTarget{Ref: ref, Confidence: ir.Speculative}}
					if err := offer(target); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}
