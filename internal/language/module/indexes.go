package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

// An index signature belongs to the defining scope, even for an imported
// receiver. Its value is read only when an operation requests that key.
func (v *valueResolver) indexSelection(t ir.Type, key ir.IntrinsicType, name string, read inference.ReadType) (ir.Selection, error) {
	if len(t.Layers) != 0 || len(t.Filters) > 0 && (name == "" || !t.AllowsMember(name)) {
		return ir.Selection{Known: true}, nil
	}
	// +spec=Only a successful key read carries the data origin forward.
	// Neither a declared field nor a dispatch target follows from the key.
	// +link=component://docs/analysis.md#索引签名
	if t.IsDecodedData() && (key == ir.String || key == ir.Number || key == "") {
		item := ir.Type{Intrinsic: ir.DecodedData, Nullable: true, Confidence: ir.Constrained}
		return ir.Selection{Known: true, Receiver: t, IndexRead: true, OpenIndex: true, BuiltinProperty: &item}, nil
	}
	site := v.shapeSite(t)
	flow := v.files[site.Path].Values
	if flow == nil || len(flow.Indexes[site.Span]) == 0 {
		return ir.Selection{Known: true}, nil
	}
	if t.Symbol.Anchor.IsDeclaration() && t.Application.Path != "" {
		frame := v.substitution(t.Symbol.Anchor, t.Application)
		t.Bindings = append(ir.TypeMapper{frame}, t.Bindings...)
	}
	index, err := v.projection(read).SelectIndex(flow.Indexes[site.Span], t.Bindings, key, name)
	if err != nil || !index.HasResult() {
		return index, err
	}
	t.Confidence = t.Confidence.Weaker(ir.Constrained)
	index.Receiver = t
	return index, nil
}

func (v *valueResolver) indexValue(t ir.Type, key ir.IntrinsicType, read inference.ReadType) (ir.Type, error) {
	if key == "" {
		var err error
		t, err = v.apparentType(t, read)
		if err != nil {
			return ir.Type{}, err
		}
		if t.Structural.Path != "" {
			t, err = v.objectLookup(read).EnumerationSource(t)
			if err != nil || !t.Known() {
				return ir.Type{}, err
			}
		}
		if item := types.ArrayElement(t); item.Known() {
			return item, nil
		}
	}
	selected, err := v.indexSelection(t, key, "", read)
	if err != nil || !selected.HasResult() {
		return ir.Type{}, err
	}
	return v.memberResult(selected, ir.MemberValue, ir.SourceLocation{}, read)
}

// +spec=An unavailable imported key does not prove presence. A single open
// string signature can still constrain the value of a successful read.
// +why=An empty solver input alone is not evidence. A later literal key
// could select a different member and the solver cannot retract a type.
// +link=component://docs/analysis.md#索引签名
func (v *valueResolver) opaqueIndexRead(f ir.Facts, key ir.Span, input ir.Type, read inference.ReadType) (ir.Type, error) {
	site := input.Structural
	if site.Path == "" || len(input.Layers) != 0 || len(input.Filters) != 0 {
		return ir.Type{}, nil
	}
	flow := v.files[site.Path].Values
	if len(flow.Indexes[site.Span]) != 1 || len(flow.Objects[site.Span]) != 0 {
		return ir.Type{}, nil
	}
	ok, err := v.opaqueKey(f, key, read)
	if err != nil || !ok {
		return ir.Type{}, err
	}
	value, err := v.indexValue(input, ir.String, read)
	if err != nil || !value.Known() {
		return ir.Type{}, err
	}
	value.Nullable = true
	return value, nil
}

func (v *valueResolver) opaqueKey(f ir.Facts, key ir.Span, read inference.ReadType) (bool, error) {
	expr := f.Values.Values[key]
	if expr.Op == ir.ValueName {
		return v.opaqueOperand(f, key), nil
	}
	if expr.Op != ir.MemberValue {
		return false, nil
	}
	if v.opaqueOperand(f, expr.Input) {
		return true, nil
	}
	// An interface can add local members to a filtered imported base.
	// A local override owns its type even when that type is still pending.
	receivers := read(ir.ExpressionKey{Path: f.Path, Span: expr.Input})
	if len(receivers) != 1 {
		return false, nil
	}
	t := receivers[0]
	if !t.Symbol.Anchor.IsDeclaration() || len(t.Layers) != 0 || !t.AllowsMember(expr.Name) {
		return false, nil
	}
	site := v.shapeSite(t)
	owner := v.files[site.Path]
	if owner.Values == nil {
		return false, nil
	}
	base, ok := owner.Values.ComputedBases[site.Span]
	if !ok {
		return false, nil
	}
	operand := ir.ExpressionKey{Path: site.Path, Span: base.Application, Role: ir.TypeArgument}
	if !v.opaqueType(owner, writtenOperand(owner, operand)) {
		return false, nil
	}
	members, err := v.lookupMembers(t, expr.Name)
	if err != nil || len(members) != 0 {
		return false, err
	}
	application, err := v.baseApplication(t, base, read)
	if err != nil {
		return false, err
	}
	filter, _, err := v.evaluation(read).MemberFilter(application)
	return len(filter.Names) != 0 && filter.Allows(expr.Name), err
}

func (v *valueResolver) opaqueOperand(f ir.Facts, at ir.Span) bool {
	expr := f.Values.Values[at]
	if expr.Op != ir.ValueName {
		return false
	}
	if v.unavailableImport(f, expr.Name, at, ir.ValueSpace) {
		return true
	}
	site := v.graph.Names[ir.SourceLocation{Path: f.Path, Span: at}].ValueSite
	owner := v.files[site.Path]
	return owner.Values != nil && v.opaqueType(owner, owner.Values.Values[site.Span])
}

func (v *valueResolver) opaqueType(f ir.Facts, expr ir.ValueExpr) bool {
	if expr.Op != ir.NamedType || expr.Qualifier != "" || expr.Nullable || len(expr.Layers) != 0 || len(expr.Filters) != 0 {
		return false
	}
	_, parameter := f.Lexical.Parameter(expr.Name, expr.Input)
	return !parameter && v.unavailableImport(f, expr.Name, expr.Input, ir.TypeSpace)
}
