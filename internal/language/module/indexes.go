package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

func (v *valueResolver) indexSelection(t ir.Type, key ir.IntrinsicType, name string) ir.Selection {
	if len(t.Layers) != 0 || len(t.Filters) > 0 && (name == "" || !t.AllowsMember(name)) {
		return ir.Selection{Known: true}
	}
	// +spec=A modeled index supplies a value for a successful read.
	// It provides neither a field declaration nor a dispatch target.
	// +link=component://docs/analysis.md#索引签名
	if index := v.library.Index(t); index != nil && (key == "" || slices.Contains(index.Keys, key)) {
		t.Confidence = t.Confidence.Weaker(ir.Constrained)
		return ir.Selection{Known: true, Receiver: t, IndexRead: true, OpenIndex: true, BuiltinProperty: &index.Value}
	}
	return ir.Selection{Known: true}
}
