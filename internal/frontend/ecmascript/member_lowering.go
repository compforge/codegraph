package ecmascript

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/compiler/analysis/inference"
	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// memberLowering maps one component's checker or provider evidence to this
// compilation's source identities. No SDK objects enter the shared graph.
type memberLowering struct {
	targets     sourceMembers
	operands    receiverOperands
	batch       *tsprogram.Batch
	results     map[pkg.MemberSite]pkg.ReceiverType
	lookup      inference.MemberRule
	usesChecker bool
}

func (l *memberLowering) apply(ctx context.Context, g *ir.Graph, query extension.MemberQuery, methods []methodCandidate) error {
	batch, results := l.batch, l.results
	sites := query.Sites
	if len(batch.DynamicReceivers) > 0 && g.Preparation.DynamicReceivers == nil {
		g.Preparation.DynamicReceivers = make(map[ir.SourceLocation]bool)
	}
	for _, site := range batch.DynamicReceivers {
		g.Preparation.DynamicReceivers[ir.SourceLocation{Path: site.Path, Span: ir.Span{Start: site.StartByte, End: site.EndByte}}] = true
	}
	for _, i := range batch.ExternalNames {
		g.Bindings[i].Origin = pkg.OriginExternal
	}
	if err := recordMethods(ctx, g, methods, results); err != nil {
		return err
	}
	if len(sites) == 0 {
		return ctx.Err()
	}
	targets, err := indexSourceMembers(ctx, g, query.Sources, results, batch)
	if err != nil {
		return err
	}
	l.targets = targets

	// A projected operand can refer to a direct selection in another file.
	// Visit direct sites first, preserving query order within each group.
	for _, projected := range []bool{false, true} {
		if projected && len(l.batch.Projections) == 0 {
			break
		}
		for _, s := range sites {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, ok := l.batch.Projections[s]; ok != projected {
				continue
			}
			if err := l.lowerSite(ctx, g, s, projected); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func recordPropertyReference(g *ir.Graph, at ir.SourceLocation, sel ir.Selection) {
	if g.Preparation.PropertyReferences == nil {
		g.Preparation.PropertyReferences = make(map[ir.SourceLocation]ir.Selection)
	}
	g.Preparation.PropertyReferences[at] = sel
}

func (l *memberLowering) lowerSite(ctx context.Context, g *ir.Graph, s pkg.MemberSite, projected bool) error {
	targets, operands, batch := l.targets, l.operands, l.batch
	at := ir.SourceLocation{Path: s.Path, Span: ir.Span{Start: s.StartByte, End: s.EndByte}}
	evidence := batch.Evidence[s]
	if origins := evidence.PropertyOrigins; len(origins) > 0 {
		sel, err := targets.propertySelection(ctx, g, s, origins, operands)
		if err != nil {
			return err
		}
		if sel.Known {
			recordPropertyReference(g, at, sel)
		}
		return nil
	}
	if projected {
		return l.lowerProjection(ctx, g, s, at)
	}
	proof, ok := l.results[s]
	if !ok {
		return l.lowerMissing(ctx, g, s, at)
	}
	factory := proof.Function.Path != "" || proof.CalleeEndByte != 0
	if factory || proof.Member.Path != "" || proof.Class.Path != "" {
		matches, err := matchesReceiver(ctx, g, s, proof, factory, false, operands)
		if err != nil {
			return err
		}
		if proof.MemberOrigin != "" || proof.Builtin != "" || !matches {
			return nil
		}
	}

	if proof.Member.Path != "" {
		if sel, ok := targets.selection(g, s.Name, proof); ok {
			if evidence := batch.Properties[s]; l.usesChecker && len(sel.Members) == 1 && !sel.Members[0].Inherited && (evidence == tsprogram.DirectProperty || evidence == tsprogram.MergedProperty) {
				ref := sel.Members[0].Ref
				parent := g.Scope.Files[ref.Path].Declarations[ref.Declaration].Parent
				if merged := len(g.SymbolOf(ir.DeclarationRef(ref.Path, parent)).Declarations) > 1; merged == (evidence == tsprogram.MergedProperty) {
					sel.Members[0].Confidence, sel.Receiver.Confidence = ir.Exact, ir.Exact
				}
			}
			if err := g.Values.Charge(1); err != nil {
				return err
			}
			if member := evidence.Declaration; member.Path != "" && sel.Property != nil {
				if declaration, found := targets.selection(g, s.Name, pkg.ReceiverType{Member: member}); found {
					recordPropertyReference(g, at, declaration)
				}
			}
			g.Selections[at] = sel
			if l.usesChecker {
				targets.recordExpression(g, s, batch)
			}
		}
		return nil
	}
	if proof.MemberOrigin != "" {
		if proof.MemberOrigin.OutsideRepository() && proof.Builtin == "" && proof.Class.Path == "" {
			// Origin alone does not establish a typed receiver. In particular,
			// a callback property must keep its unresolved dispatch reason.
			property := batch.Properties[s] == tsprogram.IndexRead || proof.CallableProperty
			g.Selections[at] = ir.Selection{
				Known: property, ExternalProperty: property,
				MemberOrigin: proof.MemberOrigin, ExternalCallable: proof.Method || proof.CallableProperty,
			}
			if len(batch.SummaryTypes) > 0 {
				targets.recordExpression(g, s, batch)
			}
		}
		return nil
	}
	return l.lowerReceiverType(g, s, at, proof)
}

// Absence of a proof leaves the site open. Only a checked missing member
// on the same binding can rule out fallback.
func (l *memberLowering) lowerMissing(ctx context.Context, g *ir.Graph, s pkg.MemberSite, at ir.SourceLocation) error {
	targets, operands, batch := l.targets, l.operands, l.batch
	if e := batch.Expressions[pkg.Location{Path: s.Path, StartByte: s.ReceiverStartByte, EndByte: s.ReceiverEndByte}]; e.Value.MayBeUndefined {
		targets.recordExpression(g, s, batch)
	}
	if missing, found := batch.Missing[s]; found {
		owner, admitted := targets.types[sourceLocation(missing.Owner)]
		receiver := ir.SourceLocation{Path: s.Path, Span: ir.Span{Start: s.ReceiverStartByte, End: s.ReceiverEndByte}}
		if (!admitted && !missing.Composite) || g.Resolution.Names.At(receiver).ValueSite != sourceLocation(missing.Binding) {
			return nil
		}
		match, err := matchesReceiver(ctx, g, s, pkg.ReceiverType{}, false, false, operands)
		if err != nil {
			return err
		}
		if match {
			sel := ir.Selection{Known: true}
			if !missing.Composite {
				sel.Receiver = ir.Type{Symbol: g.SymbolOf(owner).ID, Confidence: ir.Constrained}
			}
			g.Selections[at] = sel
		}
	}
	return nil
}

// +spec=A declaration shared by reaching values supports navigation even
// when it cannot justify dispatching the call to that declaration.
// +link=component://docs/compiler/pipeline.md#阶段验证与调试
func (l *memberLowering) lowerProjection(ctx context.Context, g *ir.Graph, s pkg.MemberSite, at ir.SourceLocation) error {
	targets, operands, batch := l.targets, l.operands, l.batch
	evidence := batch.Evidence[s]
	inputs := batch.Projections[s]
	sel, err := targets.projectedSelection(ctx, g, s, inputs, evidence.Operands, operands)
	if err != nil {
		return err
	}

	if sel.ProjectedOperand && inputs[0].Factory.Path != "" && !targets.recordReturnedField(g, s, batch) {
		sel = ir.Selection{Known: true}
	}
	if member := evidence.Declaration; member.Path != "" && sel.ProjectedOperand {
		if declaration, found := targets.selection(g, s.Name, pkg.ReceiverType{Member: member}); found {
			recordPropertyReference(g, at, declaration)
		}
		if batch.PropertyUses[s] == ir.CallTargetUse {
			sel = ir.Selection{Known: true}
		}
	}
	g.Selections[at] = sel
	recordArrayLoad(g, batch.Arrays[s], sel)
	if sel.ProjectedOperand && len(inputs) == 1 && inputs[0].Return {
		targets.recordExpression(g, s, batch)
	}
	return nil

}

func (l *memberLowering) lowerReceiverType(g *ir.Graph, s pkg.MemberSite, at ir.SourceLocation, proof pkg.ReceiverType) error {
	targets, batch := l.targets, l.batch
	var t ir.Type
	switch proof.Builtin {
	case "string", "number", "boolean", "?[]":
		if proof.Class.Path != "" {
			return nil
		}
		t = declarationType(proof.Builtin)
	case "":
		ref, found := targets.classes[sourceLocation(proof.Class)]
		if !found {
			return nil
		}
		t = ir.Type{Symbol: g.SymbolOf(ref).ID, Confidence: ir.Constrained}
	default:
		return nil
	}
	key := ir.ExpressionKey{Path: s.Path, Span: ir.Span{Start: s.ReceiverStartByte, End: s.ReceiverEndByte}}
	// The SDK has proved an array, even if its element type is
	// unavailable. A shape-only read must not imply an element result.
	if l.usesChecker && proof.Builtin == "?[]" && (s.Name == "join" || s.Name == "length") {
		key.Role = ir.ArrayReceiver
	}
	v, _ := g.Values.Lookup(key)
	if len(v.Types) > 0 && !v.Types[0].SameType(t) {
		return fmt.Errorf("conflicting receiver types in %s at byte %d", key.Path, key.Start)
	}
	sel, err := inference.Select(&g.Values, t, s.Name, l.lookup)
	if err != nil {
		return err
	}
	if l.usesChecker && key.Role != ir.ArrayReceiver {
		targets.recordExpression(g, s, batch)
		if proved, ok := g.Values.Lookup(key); ok && len(proved.Types) == 1 && proved.Types[0].Intrinsic == t.Intrinsic {
			v.Inputs = proved.Inputs
		}
	}
	v.Types = ir.TypeSet{t}
	g.Values.Record(key, v)
	if sel.Known {
		g.Selections[at] = sel
	}
	return nil
}
