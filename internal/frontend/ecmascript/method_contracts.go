package ecmascript

import (
	"context"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

type methodCandidate struct {
	site pkg.MemberSite
	edge ir.EdgeProof
}

// Start at each bound parent, not at the declaring class, where the new method
// would shadow the very declaration we want to find.
func methodCandidates(ctx context.Context, g *ir.Graph, paths []string, limit int) ([]methodCandidate, error) {
	index := g.Index
	var candidates []methodCandidate
	for _, path := range paths {
		f := index.Files[path]
		if f.Language == "javascript" {
			continue
		}
		// +spec=The hierarchy edge spans the applied base. The receiver
		// provider expects only its terminal identifier, including for
		// custom providers. Retain both ranges from the same syntax fact.
		operands := map[ir.Span]ir.Span{}
		for _, relation := range f.TypeRelations {
			if relation.Operand.End > relation.Operand.Start {
				operands[relation.Span] = relation.Operand
			}
		}
		for i, d := range f.Declarations {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if d.Parent < 0 || d.Kind != "method" || d.Accessor != "" || d.Name == "constructor" || strings.HasPrefix(d.Name, "#") {
				continue
			}
			owner := ir.DeclarationRef(path, d.Parent)
			if index.Nodes[owner].NodeKind != pkg.Class || len(index.Namespace(owner).Members(d.Name)) != 1 {
				continue
			}
			source := ir.DeclarationRef(path, i)
			for _, parent := range g.Resolution.Hierarchy.Clauses(owner) {
				if parent.Source == parent.Target || parent.RelationKind == pkg.Extends && index.Nodes[parent.Target].NodeKind != pkg.Class {
					continue
				}
				root := ir.BindingTarget{Ref: parent.Target, Confidence: parent.Confidence}
				targets, err := g.Resolution.Hierarchy.Lookup(ctx, []ir.BindingTarget{root}, d.Name, func(ir.Ref) bool { return true }, limit-len(candidates))
				if err != nil {
					return nil, err
				}
				if len(targets) != 1 || targets[0].Ref == source {
					continue
				}
				target := targets[0]
				base := index.Files[target.Path].Declarations[target.Declaration]
				if base.Accessor != "" {
					continue
				}
				kind, basis := pkg.Overrides, "base_method"
				if parent.RelationKind == pkg.Implements {
					kind, basis = pkg.Implements, "interface_method"
				}
				operand, ok := operands[parent.Span]
				if !ok {
					operand = parent.Span
				}
				candidates = append(candidates, methodCandidate{
					site: pkg.MemberSite{Path: path, Name: d.Name, StartByte: d.NameSpan.Start, EndByte: d.NameSpan.End,
						ReceiverStartByte: operand.Start, ReceiverEndByte: operand.End},
					edge: index.ContractEdge(source, target.Ref, kind, basis, target.Confidence.Weaker(ir.Constrained)),
				})
			}
		}
	}
	return candidates, nil
}

// +spec=The provider must confirm the same unique declaration as hierarchy lookup.
// +link=component://docs/frontend/typescript.md#方法契约
func recordMethods(ctx context.Context, g *ir.Graph, candidates []methodCandidate, results map[pkg.MemberSite]pkg.ReceiverType) error {
	var edges []ir.EdgeProof
	for _, m := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		proof := results[m.site]
		if !proof.Method || proof.MemberOrigin != "" || proof.Builtin != "" || proof.Class.Path != "" || proof.Function.Path != "" || proof.CalleeEndByte != 0 {
			continue
		}
		target := m.edge.Key.Target
		if proof.Member.Path == target.Path && sourceLocation(proof.Member).Span == g.Index.Files[target.Path].Declarations[target.Declaration].NameSpan {
			edges = append(edges, m.edge)
		}
	}
	return g.RecordRelations(edges, nil)
}
