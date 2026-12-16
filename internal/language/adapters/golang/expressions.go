package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

// Shapes retain the document in which names and imports were written.
// All computed projections read their operands through the snapshot worklist.
func structuralType(path string, shape *GoType) semantic.Type {
	return semantic.Type{Structural: semantic.ExpressionKey{Path: path, Shape: shape}, Confidence: semantic.Constrained}
}

// Expression keys use shape identity. Reuse one addressable view per shape
// across fixed-point iterations without mutating extracted facts.
func (m *methodIndex) projectedValue(path string, shape *GoType, addressable bool) semantic.Type {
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
func expressions(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	methods := methodsFor(g)
	methods.addressable = map[*GoType]*GoType{}
	files := g.Scope.Files
	rule := func(site semantic.ExpressionKey, read semantic.ReadType) (semantic.TypeSet, error) {
		step := *methods
		step.read = read
		return inferReceiver(ctx, files[site.Path], typeShape(site.Shape), files, &step, limit)
	}
	for _, path := range paths {
		f := files[path]
		solve := func(hints []*GoType) error {
			for _, hint := range hints {
				if !hint.projected() {
					continue
				}
				if err := g.Values.Solve(ctx, semantic.ExpressionKey{Path: path, Shape: hint}, rule); err != nil {
					return err
				}
			}
			return ctx.Err()
		}
		// Only record selections after their operands have converged.
		selectAt := func(at Span, name string, receivers []*GoType) error {
			if _, ok := g.Selections[semantic.SourceLocation{Path: path, Span: at}]; ok {
				return ctx.Err()
			}
			if err := solve(receivers); err != nil {
				return err
			}
			selection, err := methods.selectMember(ctx, f, at, name, receivers, limit)
			if err != nil {
				return err
			}
			g.Selections[semantic.SourceLocation{Path: path, Span: at}] = selection
			return nil
		}
		for _, i := range g.MemberUses[path] {
			ref := f.References[i]
			receivers := usage(ref.Extension).Receivers
			if !ref.Member && ref.Receiver != "" {
				receivers = []*GoType{{Name: ref.Receiver}}
			}
			if err := selectAt(ref.Span, ref.Name, receivers); err != nil {
				return err
			}
		}
		imports := methods.namespaces.importedFiles(f)
		for call := range f.CandidateCalls {
			if !call.Blocked && call.Receiver != "" && len(imports[call.Receiver]) == 0 {
				if err := selectAt(call.NameSpan, call.Name, []*GoType{{Name: call.Receiver}}); err != nil {
					return err
				}
			}
			for _, hint := range call.Targets {
				if hint.Module != "" && hint.NameSpan.End > hint.NameSpan.Start && len(imports[hint.Module]) == 0 {
					if err := selectAt(hint.NameSpan, hint.Name, []*GoType{{Name: hint.Module}}); err != nil {
						return err
					}
				}
			}
			for _, sel := range usage(call.Extension).Methods {
				if err := selectAt(sel.at, sel.name, sel.receivers); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

func (m *methodIndex) receiverValues(path string, hint *GoType) semantic.TypeSet {
	if hint == nil {
		return nil
	}
	return m.read(semantic.ExpressionKey{Path: path, Shape: hint})
}

func inferReceiver(ctx context.Context, source semantic.Facts, hint *GoType, files map[string]semantic.Facts, methods *methodIndex, limit int) (semantic.TypeSet, error) {
	if hint.Kind == "result" {
		return goCallResultTypes(ctx, source, hint, files, methods, limit)
	}
	if hint.Kind == "member" {
		members, _, err := goMembers(ctx, source, hint.Name, hint.Inputs, files, methods, limit)
		if err != nil {
			return nil, err
		}
		var out semantic.TypeSet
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
		return semantic.TypeSet{structuralType(source.Path, hint)}, nil
	}
	var out semantic.TypeSet
	type container struct {
		Ref
		addressable bool
	}
	seen := map[container]bool{}
	var project func(semantic.Facts, *GoType, bool) error
	project = func(owner semantic.Facts, typ *GoType, addressable bool) error {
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
