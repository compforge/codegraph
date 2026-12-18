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
	budget := func(limit int) func(int) error {
		g := ir.NewValueGraph(limit)
		return g.Charge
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
		got, err := SelectIndex([]ir.IndexSignature{finite}, tc.key, tc.name, budget(3))
		if err != nil || (got == value) != tc.want {
			t.Fatal(tc, got, err)
		}
	}
	for _, key := range []ir.IntrinsicType{"", ir.Number} {
		got, err := SelectIndex([]ir.IndexSignature{open, open}, key, "", budget(2))
		if err != nil || got.Path != "" {
			t.Fatal(got, err)
		}
	}
	got, err := SelectIndex([]ir.IndexSignature{finite}, ir.String, "a", budget(2))
	var limit *ir.LimitError
	if !errors.As(err, &limit) || limit.Resource != "TypeSteps" || got.Path != "" {
		t.Fatal(got, err)
	}
}
