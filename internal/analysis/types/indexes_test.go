package types

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Finite domains permit enumeration and exact names. Unknown keys,
// ambiguous domains and exhausted budgets cannot pick a value by order.
// +link=component://docs/analysis.md#索引签名
func TestSelectIndex(t *testing.T) {
	projection := func(limit int) Projection {
		g := ir.NewValueGraph(limit)
		return Projection{Charge: g.Charge}
	}
	value := ir.ExpressionKey{Path: "model", Role: ir.TypeArgument, Slot: 1}
	finite := ir.IndexSignature{Key: ir.String, Names: []string{"a", "b"}, Value: value}
	open := ir.IndexSignature{Key: ir.Number, Value: value}
	for _, tc := range []struct {
		key  ir.IntrinsicType
		name string
		want bool
	}{
		{ir.String, "a", true}, {ir.String, "missing", false},
		{ir.String, "", false}, {ir.Number, "", false}, {"", "", true},
	} {
		got, err := projection(3).SelectIndex([]ir.IndexSignature{finite}, nil, tc.key, tc.name)
		if err != nil || !got.Known || (got.Operand == value) != tc.want || got.IndexRead != tc.want || got.OpenIndex {
			t.Fatal(tc, got, err)
		}
	}
	domain := ir.ExpressionKey{Path: "model", Role: ir.TypeArgument}
	alias := ir.IndexSignature{Domain: domain, Value: value}
	var resolved ir.Type
	p := projection(20)
	p.Read = func(at ir.ExpressionKey) (ir.Type, error) {
		if at != domain {
			t.Fatalf("unexpected operand %v", at)
		}
		return resolved, nil
	}
	for _, tc := range []struct {
		key         ir.Type
		known, open bool
	}{
		{ir.Type{}, false, false},
		{ir.Type{Intrinsic: ir.String}, true, true},
		{ir.Type{Intrinsic: ir.String, Literal: &ir.Literal{Kind: "string", Value: "a"}}, true, false},
	} {
		resolved = tc.key
		got, err := p.SelectIndex([]ir.IndexSignature{alias}, nil, ir.String, "a")
		if err != nil || got.Known != tc.known || got.OpenIndex != tc.open || got.HasResult() != tc.known {
			t.Fatal(tc, got, err)
		}
	}
	for _, key := range []ir.IntrinsicType{"", ir.Number} {
		got, err := projection(2).SelectIndex([]ir.IndexSignature{open, open}, nil, key, "")
		if err != nil || got.HasResult() {
			t.Fatal(got, err)
		}
	}
	got, err := projection(2).SelectIndex([]ir.IndexSignature{finite}, nil, ir.String, "a")
	var limit *ir.LimitError
	if !errors.As(err, &limit) || limit.Resource != "TypeSteps" || got.HasResult() {
		t.Fatal(got, err)
	}
}
