package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

func resolveCallTargets(ctx context.Context, f ir.Facts, call ir.Call, files map[string]ir.Facts, methods *methodIndex, limit int) ([]ir.UseBinding, error) {
	var proofs []ir.UseBinding

	type proofKey struct {
		Target     Ref
		Basis      string
		Confidence ir.Confidence
	}
	seen := map[proofKey]bool{}
	add := func(target Ref, basis string, confidence ir.Confidence) error {
		proof := proofKey{target, basis, confidence}
		if seen[proof] {
			return nil
		}
		if len(proofs) >= limit {
			return ErrEdgeLimit
		}
		seen[proof] = true
		proofs = append(proofs, ir.UseBinding{Target: target, Confidence: confidence, Basis: basis})
		return nil
	}
	// A typed selector uses the same lookup for calls, method values and
	// result propagation. Failed selection must not fall back to a namesake.
	var fallback []CallTarget
	bindMethod := func(selector methodSelector) error {
		selection := methods.graph.Selections[ir.SourceLocation{Path: f.Path, Span: selector.at}]
		if !selection.Known && selector.allowName {
			fallback = append(fallback, CallTarget{Name: selector.name, Kind: "method", Basis: "method_name"})
		}
		for _, m := range selection.Members {
			if files[m.Path].Declarations[m.Declaration].Kind != "method" {
				continue
			}
			basis := "receiver_type"
			if m.Inherited {
				basis = "inherited_method"
			}
			if err := add(m.Ref, basis, ir.Constrained); err != nil {
				return err
			}
		}
		return nil
	}
	if !call.Blocked && call.Receiver != "" {
		if err := bindMethod(methodSelector{at: call.NameSpan, name: call.Name}); err != nil {
			return nil, err
		}
	}
	for _, selector := range usage(call.Extension).Methods {
		if err := bindMethod(selector); err != nil {
			return nil, err
		}
	}
	for _, hint := range append(fallback, call.Targets...) {
		if hint.Kind == "method" && hint.ReceiverType != "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if hint.Kind == "function" {
			// A package-local method expression looks like an imported function
			// until name binding has established the package namespace.
			if hint.Module != "" && len(methods.namespaces.importedFiles(f)[hint.Module]) == 0 {
				if err := bindMethod(methodSelector{at: hint.NameSpan, name: hint.Name}); err != nil {
					return nil, err
				}
			}
			continue
		}
		paths := methods.namespaces.ScopeFiles(f)
		for _, name := range paths {
			for i, d := range files[name].Declarations {
				if d.Name != hint.Name || d.Kind != hint.Kind {
					continue
				}
				if err := add(ir.SourceRef(name, i), hint.Basis, ir.Speculative); err != nil {
					return nil, err
				}
			}
		}
	}
	return proofs, nil
}
