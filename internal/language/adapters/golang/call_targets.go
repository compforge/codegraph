package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis/binding"
	"github.com/compforge/codegraph/internal/ir"
)

func methodHints(ctx context.Context, g *ir.Graph, ns *NamespaceIndex, call ir.CallOperand, hints *binding.CallHints) error {
	files := g.Scope.Files
	f := files[call.Path]
	// A typed selector uses the same lookup for calls, method values and
	// result propagation. Failed selection must not fall back to a namesake.
	var fallback []string
	bindMethod := func(selector methodSelector) error {
		selection := g.Selections[ir.SourceLocation{Path: f.Path, Span: selector.at}]
		// An unnamed interface can have a signature without a source
		// member. Keep speculative candidates only for untyped operands.
		if selector.allowName && len(selection.Members) == 0 && !selection.Known {
			fallback = append(fallback, selector.name)
		}
		for _, m := range selection.Members {
			if files[m.Path].Declarations[m.Declaration].Kind != "method" {
				continue
			}
			if err := hints.Add(m, "receiver_type", ir.Constrained); err != nil {
				return err
			}
		}
		return nil
	}
	if !call.Blocked && call.Receiver != "" {
		if err := bindMethod(methodSelector{at: call.NameSpan, name: call.Name}); err != nil {
			return err
		}
	}
	for _, selector := range usage(call.Extension).Methods {
		if err := bindMethod(selector); err != nil {
			return err
		}
	}
	for _, hint := range call.Targets {
		if hint.Kind == "method" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// A package-local method expression looks like an imported function
		// until name binding has established the package namespace.
		if hint.Module != "" && len(ns.importedFiles(f)[hint.Module]) == 0 {
			if err := bindMethod(methodSelector{at: hint.NameSpan, name: hint.Name}); err != nil {
				return err
			}
		}
	}
	for _, method := range fallback {
		if err := ctx.Err(); err != nil {
			return err
		}
		paths := ns.ScopeFiles(f)
		for _, name := range paths {
			for i, d := range files[name].Declarations {
				if d.Name != method || d.Kind != "method" {
					continue
				}
				target := ir.MethodTarget{BindingTarget: ir.BindingTarget{Ref: ir.SourceRef(name, i), Confidence: ir.Speculative}}
				if err := hints.Add(target, "method_name", ir.Speculative); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
