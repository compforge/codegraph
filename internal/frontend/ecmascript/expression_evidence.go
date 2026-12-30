package ecmascript

import (
	"github.com/compforge/codegraph/internal/compiler/analysis/types"
	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func recordArrayLoad(g *ir.Graph, input tsprogram.CheckedValue, sel ir.Selection) {
	if input.Key.Path == "" {
		return
	}
	var element ir.Type
	if input.Intrinsic == ir.Unknown {
		element = ir.Type{Intrinsic: ir.Unknown, Confidence: ir.Constrained}
	} else if sel.ProjectedOperand {
		element = sel.Receiver
		for i, part := range sel.Parts {
			if i == 0 {
				element = part.Receiver
			}
			if !element.SameType(part.Receiver) {
				return
			}
		}
	}
	if !element.Known() {
		return
	}
	element.Layers = append([]ir.TypeLayer{ir.ArrayLayer}, element.Layers...)
	g.Values.Record(input.Key, ir.Value{Inputs: input.Inputs, Types: ir.TypeSet{element}})
}

// A returned literal has one receiver even when conditional copies
// supply different writes. Preserve their own keys and input positions.
func (targets sourceMembers) recordReturnedField(g *ir.Graph, site pkg.MemberSite, batch *tsprogram.Batch) bool {
	at := pkg.Location{Path: site.Path, StartByte: site.ReceiverStartByte, EndByte: site.ReceiverEndByte}
	expr := batch.Expressions[at]
	read := g.Scope.Files[site.Path].Values.Values[sourceLocation(at).Span]
	key := ir.SourceLocation{Path: site.Path, Span: read.Selector}
	if len(expr.Fields) == 0 || read.Name == "" || key.End == 0 || g.Selections[key].Known {
		return false
	}
	selected := ir.Selection{Known: true, Receiver: ir.Type{Confidence: ir.Constrained}}
	for _, field := range expr.Fields {
		part, ok := targets.selection(g, read.Name, pkg.ReceiverType{Member: field})
		if !ok || part.Property == nil {
			return false
		}
		selected.Parts = append(selected.Parts, part)
	}
	if len(selected.Parts) == 1 {
		selected = selected.Parts[0]
	}
	g.Selections[key] = selected
	targets.recordExpression(g, site, batch)
	return true
}

// +spec=Only an admitted member selection can publish its SDK receiver
// evidence. A missing type stays unknown even when a name is bound.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func (targets sourceMembers) recordExpression(g *ir.Graph, site pkg.MemberSite, batch *tsprogram.Batch) {
	at := pkg.Location{Path: site.Path, StartByte: site.ReceiverStartByte, EndByte: site.ReceiverEndByte}
	expr, ok := batch.Expressions[at]
	if !ok {
		return
	}
	if inputs := expr.Value.Inputs; len(inputs) > 0 && inputs[0].Role == ir.DeclarationType {
		binding := g.Resolution.Names[sourceLocation(at)].ValueSite
		if binding.Path != inputs[0].Path || binding.Span != inputs[0].Span {
			return
		}
	}
	resolve := func(f tsprogram.CheckedValue) ir.Type {
		t := ir.Type{TupleView: f.TupleView, Nullable: f.Nullable, TypeReference: ir.TypeReference{Application: f.Application, Operands: f.Operands}, Layers: f.Layers, Intrinsic: f.Intrinsic, Parameter: f.Parameter, Confidence: ir.Constrained}
		if f.ReturnQuery {
			t.Expression = &ir.TypeExpression{Operator: ir.ReturnType}
		}
		if f.Library != "" {
			model := standard().applications[f.Library]
			if len(f.Operands) > 0 && model.arity != len(f.Operands) {
				return ir.Type{}
			}
			t.Intrinsic = model.kind
		}
		if f.Declaration.Path != "" {
			at := sourceLocation(f.Declaration)
			ref, ok := targets.types[at]
			if !ok {
				ref, ok = targets.functions[at]
			}
			if !ok {
				return ir.Type{}
			}
			t.Symbol = g.Index.SymbolOf(ref).ID
			if f.MayBeUndefined {
				return types.Compose(ir.Union, []ir.Type{t, {Intrinsic: ir.Undefined, Confidence: ir.Constrained}})
			}
		}
		return t
	}
	for _, checked := range expr.Signatures {
		ref, ok := targets.functions[sourceLocation(checked.Owner)]
		if !ok {
			continue
		}
		sig := g.Index.Nodes[ref].Signature()
		if sig == nil {
			s := ir.Signature{Results: []ir.Type{resolve(checked.Result)}}
			for _, p := range checked.Parameters {
				s.Parameters = append(s.Parameters, resolve(p))
			}
			sig = g.Index.RecordSignature(ref, s)
		}
		// A typeof parameter query reads the declaration slot. The callback
		// and its inferred argument types remain specific to this use.
		for slot, p := range checked.Parameters {
			if p.Key.Path == "" || sig == nil {
				continue
			}
			if _, known := g.Values.Lookup(p.Key); known {
				continue
			}
			if t := sig.Parameter(slot); t.Known() {
				g.Values.Record(p.Key, ir.Value{Types: ir.TypeSet{t}, Inputs: p.Inputs})
			}
		}
	}
	record := func(f tsprogram.CheckedValue) {
		if _, ok := g.Values.Lookup(f.Key); ok {
			return
		}
		t := resolve(f)
		if t.Known() {
			g.Values.Record(f.Key, ir.Value{Types: ir.TypeSet{t}, Inputs: f.Inputs})
		}
	}
	for _, input := range expr.Inputs {
		record(input)
	}
	record(expr.Value)
}
