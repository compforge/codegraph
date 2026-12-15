package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis"
)

// Shapes retain the document in which names and imports were written.
// All computed projections read their operands through the snapshot worklist.
func structuralType(path string, shape *GoType) analysis.Type {
	return analysis.Type{Structural: analysis.ExpressionKey{Path: path, Shape: shape}, Confidence: analysis.Constrained}
}

func goReceiverValues(ctx context.Context, source analysis.Facts, hint *GoType, files map[string]analysis.Facts, module string, methods *methodIndex, limit int) (analysis.TypeSet, error) {
	if hint == nil {
		return nil, nil
	}
	site := analysis.ExpressionKey{Path: source.Path, Shape: hint}
	if methods.read != nil {
		return methods.read(site), nil
	}
	return methods.types.TypeOf(ctx, site, func(site analysis.ExpressionKey, read analysis.ReadType) (analysis.TypeSet, error) {
		step := *methods
		step.read = read
		return inferReceiver(ctx, files[site.Path], typeShape(site.Shape), files, module, &step, limit)
	})
}

func inferReceiver(ctx context.Context, source analysis.Facts, hint *GoType, files map[string]analysis.Facts, module string, methods *methodIndex, limit int) (analysis.TypeSet, error) {
	if hint.Kind == "result" {
		return goCallResultTypes(ctx, source, hint, files, module, methods, limit)
	}
	if hint.Kind == "member" {
		members, err := goMemberReferenceTargets(ctx, source, analysis.Reference{Name: hint.Name, Extension: usageHints{Receivers: hint.Inputs}}, files, module, methods, limit)
		if err != nil {
			return nil, err
		}
		var out analysis.TypeSet
		for _, member := range members {
			owner := files[member.Path]
			d := owner.Declarations[member.Declaration]
			if d.Kind == "field" && typeShape(d.Extension) != nil {
				out = append(out, structuralType(owner.Path, typeShape(d.Extension)))
			}
		}
		return out, nil
	}
	if hint.Kind != "element" && hint.Kind != "range_key" && hint.Kind != "range_value" {
		return analysis.TypeSet{structuralType(source.Path, hint)}, nil
	}
	var out analysis.TypeSet
	seen := map[Ref]bool{}
	var project func(analysis.Facts, *GoType) error
	project = func(owner analysis.Facts, typ *GoType) error {
		values, err := goReceiverValues(ctx, owner, typ, files, module, methods, limit)
		if err != nil {
			return err
		}
		for _, value := range values {
			shape := typeShape(value.Structural.Shape)
			origin := files[value.Structural.Path]
			var element *GoType
			switch shape.Kind {
			case "map":
				element = shape.Element
				if hint.Kind == "range_key" {
					element = shape.Key
				}
			case "array":
				if hint.Kind != "range_key" {
					element = shape.Element
				}
			case "channel":
				if hint.Kind == "range_key" {
					element = shape.Element
				}
			}
			if element != nil {
				out = append(out, structuralType(origin.Path, element))
				continue
			}
			var roots []Ref
			if shape.Bound {
				if shape.Target >= 0 {
					roots = append(roots, analysis.SourceRef(origin.Path, shape.Target))
				}
			} else if shape.Name != "" {
				for _, target := range goTypeTargets(origin, shape.Name, shape.Module, files, methods.namespaces, module) {
					roots = append(roots, target.Ref)
				}
			}
			for _, root := range roots {
				if seen[root] {
					continue
				}
				seen[root] = true
				owner := files[root.Path]
				if err := project(owner, typeShape(owner.Declarations[root.Declaration].Extension)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, input := range hint.Inputs {
		if err := project(source, input); err != nil {
			return nil, err
		}
	}
	return out, nil
}
