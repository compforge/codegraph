package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis/binding"
	"github.com/compforge/codegraph/internal/ir"
)

func receiverHints(ctx context.Context, g *ir.Graph, ns *NamespaceIndex, call ir.CallOperand, hints *binding.CallHints) error {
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
		typeName := hint.ReceiverType
		if hint.Kind == "constructor" {
			typeName = hint.Name
		}
		var classes []bindingTarget
		if hint.Annotation.End > hint.Annotation.Start {
			types := g.Values.Read(ir.ExpressionKey{Path: f.Path, Span: hint.Annotation})
			for _, typ := range types {
				target := typ.Symbol.Anchor
				if target.IsDeclaration() && files[target.Path].Declarations[target.Declaration].Kind == "class" {
					classes = append(classes, bindingTarget{Ref: target, Confidence: typ.Confidence})
				}
			}
		} else if typeName != "" {
			// self/this denotes its lexical class, including nested classes that do
			// not bind as a top-level name in this module.
			if hint.Basis == "lexical_receiver" {
				for owner := call.Owner; owner >= 0; owner = f.Declarations[owner].Parent {
					d := f.Declarations[owner]
					if d.Kind == "class" && d.Name == typeName {
						classes = append(classes, bindingTarget{Ref: ir.SourceRef(f.Path, owner), Confidence: ir.Exact})
						break
					}
				}
			} else {
				at := call.NameSpan
				if hint.NameSpan.End > hint.NameSpan.Start {
					at = hint.NameSpan
				}
				binder := moduleBinder{ctx, files, hints.Remaining(), ns}
				binding, err := binder.resolveName(f, typeName, hint.Module, at, valueDeclarations)
				if err != nil {
					return err
				}
				for _, target := range binding.Targets {
					if target.IsDeclaration() && files[target.Path].Declarations[target.Declaration].Kind == "class" {
						classes = append(classes, target)
					}
				}
			}
		}
		if hint.Kind == "constructor" {
			for _, class := range classes {
				if err := offer(ir.MethodTarget{BindingTarget: class}); err != nil {
					return err
				}
			}
		} else if len(classes) > 0 {
			// A lexical this in a static member denotes the class. Other
			// receiver hints describe instances (annotations or new).
			static := hint.Basis == "lexical_receiver" && call.Owner >= 0 && isStatic(f, f.Declarations[call.Owner])
			found, err := g.Hierarchy.Lookup(ctx, classes, hint.Name, func(r Ref) bool {
				target := files[r.Path]
				return isStatic(target, target.Declarations[r.Declaration]) == static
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
			for i, d := range f.Declarations {
				// A signature or an unrelated object literal cannot supply
				// an implementation by spelling alone.
				if d.Kind == "method" && d.Name == hint.Name && d.Parent >= 0 && f.Declarations[d.Parent].Kind == "class" && !isStatic(f, d) {
					target := ir.MethodTarget{BindingTarget: bindingTarget{Ref: ir.SourceRef(f.Path, i), Confidence: ir.Speculative}}
					if err := offer(target); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func isStatic(f ir.Facts, d ir.Declaration) bool {
	return f.Values != nil && f.Values.Static[d.NameSpan]
}
