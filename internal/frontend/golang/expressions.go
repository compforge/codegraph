package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/inference"
	"github.com/compforge/codegraph/internal/compiler/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

// Shapes retain the document in which names and imports were written.
// All computed projections read their operands through the snapshot worklist.
func structuralType(path string, shape *GoType) ir.Type {
	var symbol ir.SymbolID
	if shape.symbol != nil {
		symbol = *shape.symbol
		path = symbol.Anchor.Path
	}
	return ir.Type{Symbol: symbol, Structural: ir.ExpressionKey{Path: path, Shape: shape}, Confidence: ir.Constrained}
}

func (s goSelection) mapper() ir.TypeMapper {
	if s.frame == nil {
		return nil
	}
	return ir.TypeMapper{*s.frame}
}

// +spec=Resolve arguments in the application document before binding the
// declaration's slots. Only field projection needs an instance, while the
// published selection always names the original member.
// +link=component://docs/frontend/go.md#语言能力与限制
func (s *goSelector) bind(root Ref, path string, shape *GoType, outer ir.TypeMapper) (*ir.Substitution, error) {
	if !s.project || len(shape.Arguments) == 0 {
		return nil, nil
	}
	if err := s.methods.graph.Values.Charge(len(shape.Arguments)); err != nil {
		return nil, err
	}
	decl := s.files[root.Path].Declarations[root.Declaration]
	frame := &ir.Substitution{Owner: ir.SourceLocation{Path: root.Path, Span: decl.NameSpan}}
	frame.Operands = make([]ir.Type, len(shape.Arguments))
	for i, arg := range shape.Arguments {
		if arg == nil {
			continue
		}
		t, err := s.methods.projectedValue(path, arg, false, outer)
		if err != nil {
			return nil, err
		}
		frame.Operands[i] = t
	}
	return frame, nil
}

// Expression keys use shape identity. Reuse one addressable view per shape
// across fixed-point iterations without mutating extracted facts.
func (m *methodIndex) projectedValue(path string, shape *GoType, addressable bool, bindings ir.TypeMapper) (ir.Type, error) {
	t := structuralType(path, shape)
	if shape.Parameter != nil {
		t.Parameter = *shape.Parameter
	} else if len(bindings) > 0 {
		t.Parameter = m.parameters[ir.SourceLocation{Path: path, Span: shape.Site}]
	}
	if t.Parameter.Valid() {
		addressable = addressable || shape.Pointer
	}
	// These structural operands are detached values, with no expression reads.
	t, err := types.Substitute(t, bindings, nil, m.graph.Values.Charge)
	if err != nil || !t.Known() {
		return ir.Type{}, err
	}
	shape = typeShape(t.Structural.Shape)
	if !addressable || shape.Addressable || shape.Pointer {
		return t, nil
	}
	if m.addressable[shape] == nil {
		view := *shape
		view.Addressable = true
		m.addressable[shape] = &view
	}
	t.Structural.Shape = m.addressable[shape]
	return t, nil
}

// A shape is immutable and belongs to its defining document. Only projections
// need the worklist. Direct named receivers already carry their type.
// +link=component://docs/compiler/README.md
func (checker *checker) expressions(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	defer checker.inferenceState.Release()
	methods := checker.methodsFor(g)
	methods.addressable = map[*GoType]*GoType{}
	files := g.Scope.Files
	methods.parameters = checker.params
	// Negative facts are only consumed once the worklist has settled.
	rejected := map[ir.ExpressionKey]bool{}
	rule := func(site ir.ExpressionKey, read inference.ReadType) (ir.TypeSet, error) {
		step := *methods
		step.read = read
		hint := typeShape(site.Shape)
		if hint.Kind == "result" {
			return checker.callResultTypes(files[site.Path], hint, &step, limit)
		}
		types, reject, err := inferReceiver(ctx, files[site.Path], hint, files, &step, limit)
		if reject {
			rejected[site] = true
		} else {
			delete(rejected, site)
		}
		return types, err
	}
	return methods.visitSelectors(ctx, paths, func(f Facts, at Span, _ string, hints []*GoType) error {
		site := ir.SourceLocation{Path: f.Path, Span: at}
		if selected, err := checker.project(g, site, hints, limit); err != nil || selected {
			return err
		}
		allRejected := len(hints) > 0
		for _, hint := range hints {
			key := ir.ExpressionKey{Path: f.Path, Shape: hint}
			if hint.projected() {
				if err := inference.Solve(ctx, &g.Values, key, rule); err != nil {
					return err
				}
			}
			if values := g.Values.Read(key); len(values) > 1 && checker.fromMergedResult(f.Path, []*GoType{hint}, false) && checker.conflictingReceivers(f.Path, values, methods.namespaces) {
				g.Selections[site] = ir.Selection{Known: true}
				return nil
			}
			allRejected = allRejected && rejected[key]
		}
		if allRejected {
			g.Selections[site] = ir.Selection{Known: true}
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

func inferReceiver(ctx context.Context, source ir.Facts, hint *GoType, files map[string]ir.Facts, methods *methodIndex, limit int) (ir.TypeSet, bool, error) {
	var out ir.TypeSet
	emit := func(path string, shape *GoType, addressable bool, bindings ir.TypeMapper) error {
		t, err := methods.projectedValue(path, shape, addressable, bindings)
		if t.Known() {
			out = append(out, t)
		}
		return err
	}
	lookup := goSelector{use: &source, name: hint.Name, files: files, methods: methods, limit: limit, project: true}
	if hint.Kind == "member" {
		members, _, err := lookup.members(ctx, hint.Inputs)
		if err != nil {
			return nil, false, err
		}
		// +spec=An anonymous struct needs no declaration identity to supply
		// the type of its next selector. Keep the declaring file for imports.
		// +link=component://docs/compiler/README.md#固定点求解
		for _, input := range hint.Inputs {
			if !input.projected() && input.Kind != "struct" {
				continue
			}
			for _, value := range methods.receiverValues(source.Path, input) {
				shape := typeShape(value.Structural.Shape)
				if field := shape.Fields[hint.Name]; field != nil && shape.Target < 0 {
					origin := value.Structural.Path
					if shape.structFile != "" {
						origin = shape.structFile
					}
					if !lookup.visible(origin) {
						continue
					}
					if err := emit(origin, field, input.Addressable || shape.Addressable || shape.Pointer, value.Bindings); err != nil {
						return nil, false, err
					}
				}
			}
		}
		for _, member := range members {
			owner := files[member.Path]
			d := owner.Declarations[member.Declaration]
			if d.Kind == "field" && typeShape(d.Extension) != nil {
				if err := emit(owner.Path, typeShape(d.Extension), member.addressable, member.mapper()); err != nil {
					return nil, false, err
				}
			}
		}
		return out, false, nil
	}
	if !hint.projected() {
		return ir.TypeSet{structuralType(source.Path, hint)}, false, nil
	}
	// A recursive container can repeat on one path. Sibling instances of
	// the same declaration can still project different elements.
	active := map[Ref]bool{}
	allRejected := len(hint.Inputs) > 0
	var project func(ir.Type, bool) error
	project = func(value ir.Type, addressable bool) error {
		shape := typeShape(value.Structural.Shape)
		origin := files[value.Structural.Path]
		canAddress := addressable || shape.Pointer || shape.Addressable
		element, rejected := shape.projectElement(hint.Kind)
		if rejected {
			return nil
		}
		if element != nil {
			allRejected = false
			return emit(origin.Path, element, shape.Kind == "array" && (shape.Slice || canAddress), value.Bindings)
		}
		roots := goNamedTypeRefs(origin, shape, files, methods.namespaces)
		if len(roots) == 0 {
			allRejected = false
		}
		for _, root := range roots {
			if active[root] {
				allRejected = false
				continue
			}
			frame, err := lookup.bind(root, origin.Path, shape, value.Bindings)
			if err != nil {
				return err
			}
			owner := files[root.Path]
			active[root] = true
			bases := methods.receiverValues(owner.Path, typeShape(owner.Declarations[root.Declaration].Extension))
			if len(bases) == 0 {
				allRejected = false
			}
			for _, base := range bases {
				if frame != nil {
					base.Bindings = ir.TypeMapper{*frame}
				}
				if err := project(base, canAddress); err != nil {
					return err
				}
			}
			delete(active, root)
		}
		return nil
	}
	for _, input := range hint.Inputs {
		values := methods.receiverValues(source.Path, input)
		if len(values) == 0 {
			allRejected = false
		}
		for _, value := range values {
			if err := project(value, input.Addressable); err != nil {
				return nil, false, err
			}
		}
	}
	return out, allRejected, nil
}

// An unavailable component is different from a forbidden operation.
// In particular a map can supply a key without a known value type.
func (shape *GoType) projectElement(op string) (element *GoType, rejected bool) {
	switch shape.Kind {
	case "send_channel":
		return nil, true
	case "channel":
		if op == "receive" || op == "range_key" {
			return shape.Element, false
		}
		return nil, true
	case "map":
		if op == "range_key" {
			return shape.Key, false
		}
		if op == "receive" {
			return nil, true
		}
		return shape.Element, false
	case "array":
		if op == "receive" {
			return nil, true
		}
		if op != "range_key" {
			return shape.Element, false
		}
	}
	return nil, false
}
