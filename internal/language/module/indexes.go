package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

// An index signature belongs to the defining scope, even for an imported
// receiver. Its value is read only when an operation requests that key.
func (v *valueResolver) indexSelection(t ir.Type, key ir.IntrinsicType, name string) (ir.Selection, error) {
	if len(t.Layers) != 0 || len(t.Filters) > 0 && (name == "" || !t.AllowsMember(name)) {
		return ir.Selection{}, nil
	}
	site := v.shapeSite(t)
	flow := v.files[site.Path].Values
	if flow == nil || len(flow.Indexes[site.Span]) == 0 {
		return ir.Selection{}, nil
	}
	operand, err := types.SelectIndex(flow.Indexes[site.Span], key, name, v.graph.Values.Charge)
	if err != nil || operand.Path == "" {
		return ir.Selection{}, err
	}
	if t.Symbol.Anchor.IsDeclaration() && t.Application.Path != "" {
		frame := ir.Substitution{Owner: ir.SourceLocation{Path: site.Path, Span: site.Span}, TypeReference: t.TypeReference}
		t.Bindings = append(ir.TypeMapper{frame}, t.Bindings...)
	}
	t.Confidence = t.Confidence.Weaker(ir.Constrained)
	return ir.Selection{Known: true, Receiver: t, Operand: operand}, nil
}

func (v *valueResolver) indexValue(t ir.Type, key ir.IntrinsicType, read inference.ReadType) (ir.Type, error) {
	if key == "" {
		var err error
		t, err = v.apparentType(t, read)
		if err != nil {
			return ir.Type{}, err
		}
		if item := types.ArrayElement(t); item.Known() {
			return item, nil
		}
	}
	selected, err := v.indexSelection(t, key, "")
	if err != nil || !selected.Known {
		return ir.Type{}, err
	}
	return v.memberResult(selected, ir.MemberValue, ir.SourceLocation{}, read)
}
