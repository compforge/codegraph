package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Select a unique applicable signature. A dynamic key requires an
// open domain. Enumeration may also read a complete finite domain.
// +link=component://docs/analysis.md#索引签名
func SelectIndex(indexes []ir.IndexSignature, key ir.IntrinsicType, name string, charge func(int) error) (ir.ExpressionKey, error) {
	if err := charge(len(indexes)); err != nil {
		return ir.ExpressionKey{}, err
	}
	var value ir.ExpressionKey
	for _, index := range indexes {
		if key != "" && index.Key != key {
			continue
		}
		if len(index.Names) > 0 && key != "" {
			if err := charge(len(index.Names)); err != nil {
				return ir.ExpressionKey{}, err
			}
			if name == "" || !slices.Contains(index.Names, name) {
				continue
			}
		}
		if value.Path != "" {
			return ir.ExpressionKey{}, nil
		}
		value = index.Value
	}
	return value, nil
}
