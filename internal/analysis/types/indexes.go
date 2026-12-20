package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Select a unique applicable signature. A dynamic key requires an
// open domain. Enumeration may also read a complete finite domain.
// +why=A pending domain may still contribute a finite key. Publishing
// a miss early can freeze a partial intersection in the inference solver.
// +link=component://docs/analysis.md#索引签名
func (p Projection) SelectIndex(indexes []ir.IndexSignature, bindings ir.TypeMapper, key ir.IntrinsicType, name string) (ir.Selection, error) {
	if err := p.Charge(len(indexes)); err != nil {
		return ir.Selection{}, err
	}
	selected := ir.Selection{Known: true}
	for _, index := range indexes {
		if index.Domain.Path != "" {
			var err error
			index, err = p.resolveIndex(index, bindings)
			if err != nil || index.Key == "" {
				return ir.Selection{}, err
			}
		}
		if key != "" && index.Key != key {
			continue
		}
		if len(index.Names) > 0 && key != "" {
			if err := p.Charge(len(index.Names)); err != nil {
				return ir.Selection{}, err
			}
			if name == "" || !slices.Contains(index.Names, name) {
				continue
			}
		}
		if selected.Operand.Path != "" {
			return ir.Selection{Known: true}, nil
		}
		selected.IndexRead = true
		selected.Operand = index.Value
		selected.OpenIndex = len(index.Names) == 0
	}
	return selected, nil
}

// Resolve on a copy so two applications can share the same declaration.
func (p Projection) resolveIndex(index ir.IndexSignature, bindings ir.TypeMapper) (ir.IndexSignature, error) {
	domain, err := p.Read(index.Domain)
	if err != nil {
		return ir.IndexSignature{}, err
	}
	domain, err = Substitute(domain, bindings, p.Read, p.Charge)
	if err != nil || domain.Nullable || len(domain.Layers) > 0 || len(domain.Filters) > 0 {
		return ir.IndexSignature{}, err
	}
	if domain.Literal == nil && (domain.Intrinsic == ir.String || domain.Intrinsic == ir.Number) {
		index.Key = domain.Intrinsic
		return index, nil
	}
	names, err := stringDomain(domain, p.Charge)
	if err != nil || len(names) == 0 {
		return ir.IndexSignature{}, err
	}
	index.Key, index.Names = ir.String, names
	return index, nil
}

func stringDomain(t ir.Type, charge func(int) error) ([]string, error) {
	domain, err := LiteralDomain(t, charge)
	if err != nil || len(domain) == 0 {
		return nil, err
	}
	names := make([]string, len(domain))
	for i, key := range domain {
		if key.Kind != "string" {
			return nil, nil
		}
		names[i] = key.Value
	}
	return names, nil
}
