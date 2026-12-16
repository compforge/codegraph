package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis"
)

func resolveCallTargets(ctx context.Context, f analysis.Facts, call analysis.Call, files map[string]analysis.Facts, site *analysis.CallSite, methods *methodIndex, limit int) ([]analysis.TargetProof, error) {
	var proofs []analysis.TargetProof
	source := analysis.SourceRef(f.Path, site.Owner)
	// Use the same selector span and type proof as the member reference.
	if len(call.Targets) > 0 && call.Targets[0].Kind == "method" {
		var matches []analysis.MethodTarget
		known := site.Callee != nil && site.Callee.Basis == "typed_member"
		if known {
			matches = site.Callee.Members
		} else if site.Callee == nil || site.Callee.Reason != "receiver_type_unknown" {
			resolver := valueResolver{moduleBinder{ctx, files, limit, methods.namespaces}, methods.shared, methods.types}
			var err error
			matches, known, err = resolver.receiverMembers(f, call.NameSpan, call.Name)
			if err != nil {
				return nil, err
			}
		}
		if known {
			for _, match := range matches {
				if d := files[match.Path].Declarations[match.Declaration]; d.Kind != "method" || accessor(d) != "" {
					continue
				}
				basis := "receiver_binding"
				if match.Inherited {
					basis = "inherited_method"
				}
				proofs = append(proofs, analysis.TargetProof{Target: match.Ref, Confidence: match.Confidence.Weaker(analysis.Constrained), Basis: basis})
			}
			return proofs, nil
		}
	}
	type proofKey struct {
		Target     Ref
		Basis      string
		Confidence analysis.Confidence
	}
	seen := map[proofKey]bool{}
	for _, hint := range call.Targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var targets []bindingTarget
		inherited := map[Ref]bool{}

		binder := moduleBinder{ctx, files, limit - len(proofs), methods.namespaces}
		typeName := hint.ReceiverType
		if hint.Kind == "constructor" {
			typeName = hint.Name
		}
		var classes []bindingTarget
		if hint.Annotation.End > hint.Annotation.Start {
			resolver := valueResolver{binder, methods.shared, methods.types}
			types, err := methods.types.TypeOf(ctx, analysis.ExpressionKey{Path: f.Path, Span: hint.Annotation}, resolver.infer)
			if err != nil {
				return nil, err
			}
			for _, typ := range types {
				target := typ.Symbol.Anchor
				if files[target.Path].Declarations[target.Declaration].Kind == "class" {
					classes = append(classes, bindingTarget{Ref: target, Confidence: typ.Confidence})
				}
			}
		} else if typeName != "" {
			// self/this denotes its lexical class, including nested classes that do
			// not bind as a top-level name in this module.
			if hint.Basis == "lexical_receiver" {
				for owner := site.Owner; owner >= 0; owner = f.Declarations[owner].Parent {
					d := f.Declarations[owner]
					if d.Kind == "class" && d.Name == typeName {
						classes = append(classes, bindingTarget{Ref: analysis.SourceRef(f.Path, owner), Confidence: analysis.Exact})
						break
					}
				}
			}
			lexicalClass := len(classes) > 0
			for i, d := range f.Declarations {
				if !lexicalClass && hint.Module == "" && d.Parent == -1 && d.Name == typeName && d.Kind == "class" {
					classes = append(classes, bindingTarget{Ref: analysis.SourceRef(f.Path, i), Confidence: analysis.Exact})
				}
			}
			imported, _, err := binder.useTargets(f, typeName, hint.Module, call.Span)
			if err != nil {
				return nil, err
			}
			for _, target := range imported {
				if target.IsDeclaration() && files[target.Path].Declarations[target.Declaration].Kind == "class" {
					classes = append(classes, target)
				}
			}
		}
		if hint.Kind == "constructor" {
			targets = append(targets, classes...)
		} else if len(classes) > 0 {
			// A lexical this in a static member denotes the class. Other
			// receiver hints describe instances (annotations or new).
			static := hint.Basis == "lexical_receiver" && source.IsDeclaration() && isStatic(f, f.Declarations[source.Declaration])
			found, err := methods.shared.Lookup(ctx, classes, hint.Name, func(r Ref) bool {
				target := files[r.Path]
				return isStatic(target, target.Declarations[r.Declaration]) == static
			}, limit-len(proofs))
			if err != nil {
				return nil, err
			}
			for _, target := range found {
				targets = append(targets, target.BindingTarget)
				inherited[target.Ref] = target.Inherited
			}
		} else if hint.Basis == "method_name" {
			for i, d := range f.Declarations {
				if d.Kind == "method" && d.Name == hint.Name && !isStatic(f, d) {
					targets = append(targets, bindingTarget{Ref: analysis.SourceRef(f.Path, i), Confidence: analysis.Speculative})
				}
			}
		}
		for _, target := range targets {
			if target.IsDeclaration() && accessor(files[target.Path].Declarations[target.Declaration]) != "" {
				continue
			}
			basis := hint.Basis
			confidence := analysis.Constrained
			if hint.Kind == "method" && hint.ReceiverType == "" {
				confidence = analysis.Speculative
			}
			if inherited[target.Ref] {
				basis = "inherited_method"
			}
			// Deduplicate proofs, not targets: a later hint may supply stronger evidence.
			confidence = confidence.Weaker(target.Confidence)
			proof := proofKey{target.Ref, basis, confidence}
			if seen[proof] {
				continue
			}
			if len(proofs) >= limit {
				return nil, ErrEdgeLimit
			}
			seen[proof] = true

			proofs = append(proofs, analysis.TargetProof{Target: target.Ref, Confidence: confidence, Basis: basis})
		}
	}
	return proofs, nil
}

func isStatic(f analysis.Facts, d analysis.Declaration) bool {
	return f.Values != nil && f.Values.Static[d.NameSpan]
}
