package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
)

// Shapes retain the document in which names and imports were written.
// All computed projections read their operands through the snapshot worklist.
func structuralType(path string, shape *GoType) ir.Type {
	return ir.Type{Structural: ir.ExpressionKey{Path: path, Shape: shape}, Confidence: ir.Constrained}
}

// Expression keys use shape identity. Reuse one addressable view per shape
// across fixed-point iterations without mutating extracted facts.
func (m *methodIndex) projectedValue(path string, shape *GoType, addressable bool) ir.Type {
	if !addressable || shape.Addressable || shape.Pointer {
		return structuralType(path, shape)
	}
	if m.addressable[shape] == nil {
		view := *shape
		view.Addressable = true
		m.addressable[shape] = &view
	}
	return structuralType(path, m.addressable[shape])
}

// A shape is immutable and belongs to its defining document. Only projections
// need the worklist. Direct named receivers already carry their type.
// +link=component://docs/compiler.md
func expressions(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	methods := methodsFor(g)
	methods.addressable = map[*GoType]*GoType{}
	files := g.Scope.Files
	rule := func(site ir.ExpressionKey, read inference.ReadType) (ir.TypeSet, error) {
		step := *methods
		step.read = read
		return inferReceiver(ctx, files[site.Path], typeShape(site.Shape), files, &step, limit)
	}
	return methods.visitSelectors(ctx, paths, func(f Facts, _ Span, _ string, hints []*GoType) error {
		for _, hint := range hints {
			if !hint.projected() {
				continue
			}
			if err := inference.Solve(ctx, &g.Values, ir.ExpressionKey{Path: f.Path, Shape: hint}, rule); err != nil {
				return err
			}
		}
		return ctx.Err()
	})
}

func (m *methodIndex) receiverValues(path string, hint *GoType) ir.TypeSet {
	if hint == nil {
		return nil
	}
	return m.read(ir.ExpressionKey{Path: path, Shape: hint})
}

func inferReceiver(ctx context.Context, source ir.Facts, hint *GoType, files map[string]ir.Facts, methods *methodIndex, limit int) (ir.TypeSet, error) {
	if hint.Kind == "result" {
		return goCallResultTypes(ctx, source, hint, files, methods, limit)
	}
	if hint.Kind == "member" {
		members, _, err := goMembers(ctx, source, hint.Name, hint.Inputs, files, methods, limit)
		if err != nil {
			return nil, err
		}
		var out ir.TypeSet
		// +spec=An anonymous struct needs no declaration identity to supply
		// the type of its next selector. Keep the declaring file for imports.
		// +link=component://docs/compiler.md#固定点求解
		for _, input := range hint.Inputs {
			if !input.projected() && input.Kind != "struct" {
				continue
			}
			for _, value := range methods.receiverValues(source.Path, input) {
				shape := typeShape(value.Structural.Shape)
				if field := shape.Fields[hint.Name]; field != nil {
					out = append(out, methods.projectedValue(value.Structural.Path, field, input.Addressable || shape.Addressable || shape.Pointer))
				}
			}
		}
		for _, member := range members {
			owner := files[member.Path]
			d := owner.Declarations[member.Declaration]
			if d.Kind == "field" && typeShape(d.Extension) != nil {
				out = append(out, methods.projectedValue(owner.Path, typeShape(d.Extension), member.addressable))
			}
		}
		return out, nil
	}
	if hint.Kind != "element" && hint.Kind != "range_key" && hint.Kind != "range_value" {
		return ir.TypeSet{structuralType(source.Path, hint)}, nil
	}
	var out ir.TypeSet
	type container struct {
		Ref
		addressable bool
	}
	seen := map[container]bool{}
	var project func(ir.Facts, *GoType, bool) error
	project = func(owner ir.Facts, typ *GoType, addressable bool) error {
		for _, value := range methods.receiverValues(owner.Path, typ) {
			shape := typeShape(value.Structural.Shape)
			origin := files[value.Structural.Path]
			canAddress := addressable || shape.Pointer || shape.Addressable || typ.Addressable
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
				out = append(out, methods.projectedValue(origin.Path, element, shape.Kind == "array" && (shape.Slice || canAddress)))
				continue
			}
			for _, root := range goNamedTypeRefs(origin, shape, files, methods.namespaces) {
				key := container{root, canAddress}
				if seen[key] {
					continue
				}
				seen[key] = true
				owner := files[root.Path]
				if err := project(owner, typeShape(owner.Declarations[root.Declaration].Extension), canAddress); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, input := range hint.Inputs {
		if err := project(source, input, false); err != nil {
			return nil, err
		}
	}
	return out, nil
}
