package golang

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

// A selector may implicitly take the address of a variable or follow a pointer
// on its embedding path. Neither operation changes the declaration identity.
type goSelection struct {
	Ref
	frame       *ir.Substitution // only field projections need the receiver's operands
	addressable bool
	inherited   bool
	fieldsOnly  bool // selections through a defined pointer type cannot denote methods
}

// The parser cannot distinguish a package variable from a type in a
// different file. Both can be the operand of a selector.
func qualifierReceiver(name string) []*GoType {
	return []*GoType{{Kind: "qualifier", Name: name}}
}

// Inference and final selection must enumerate exactly the same receiver sites.
func (m *methodIndex) visitSelectors(ctx context.Context, paths []string, consume func(Facts, Span, string, []*GoType) error) error {
	for _, path := range paths {
		f := m.graph.Scope.Files[path]
		// A method value can supply multiple calls. Solve its selector once.
		seen := make(map[Span]bool)
		visit := func(at Span, name string, hints []*GoType) error {
			if seen[at] {
				return ctx.Err()
			}
			seen[at] = true
			return consume(f, at, name, hints)
		}
		for _, i := range m.graph.Preparation.MemberUses[path] {
			ref := f.References[i]
			receivers := usage(ref.Extension).Receivers
			if !ref.Member && ref.Receiver != "" {
				receivers = qualifierReceiver(ref.Receiver)
			}
			if err := visit(ref.Span, ref.Name, receivers); err != nil {
				return err
			}
		}
		imports := m.namespaces.importedFiles(f)
		for call := range m.graph.Scope.Resolution.CandidateCalls(f) {
			if !call.Blocked && call.Receiver != "" && len(imports[call.Receiver]) == 0 {
				if err := visit(call.NameSpan, call.Name, qualifierReceiver(call.Receiver)); err != nil {
					return err
				}
			}
			for _, hint := range call.Targets {
				if hint.Module != "" && hint.NameSpan.End > hint.NameSpan.Start && len(imports[hint.Module]) == 0 {
					if err := visit(hint.NameSpan, hint.Name, qualifierReceiver(hint.Module)); err != nil {
						return err
					}
				}
			}
			for _, sel := range usage(call.Extension).Methods {
				if err := visit(sel.at, sel.name, sel.receivers); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

func (c *checker) members(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	defer func() { c.selectionGaps = nil }()
	methods := c.methodsFor(g)
	return methods.visitSelectors(ctx, paths, func(f Facts, at Span, name string, receivers []*GoType) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		selection, err := methods.selectMember(ctx, f, at, name, receivers, limit)
		if err != nil {
			return err
		}
		if len(selection.Members) == 0 && methods.externalProjection(f.Path, receivers) {
			selection.Known = true
			selection.Receiver = ir.Type{Intrinsic: ir.External, Confidence: ir.Constrained}
		}
		site := ir.SourceLocation{Path: f.Path, Span: at}
		selection.Known = selection.Known || c.selectionGaps[site] == partialSelection
		g.Selections[site] = selection
		return nil
	})
}

// Selections are keyed by the selector token, including method values
// reached through aliases. A worklist evaluation may read a final selection
// but must not publish a provisional receiver.
func (m *methodIndex) selectMember(ctx context.Context, f Facts, at Span, name string, hints []*GoType, limit int) (ir.Selection, error) {
	if s, ok := m.graph.Selections[ir.SourceLocation{Path: f.Path, Span: at}]; ok {
		return s, nil
	}
	lookup := goSelector{use: &f, name: name, files: m.graph.Scope.Files, methods: m, limit: limit}
	matches, known, err := lookup.members(ctx, hints)
	if err != nil {
		return ir.Selection{}, err
	}
	selected := ir.Selection{Known: known}
	for _, match := range matches {
		selected.Members = append(selected.Members, ir.MethodTarget{BindingTarget: bindingTarget{Ref: match.Ref, Confidence: ir.Constrained}, Inherited: match.inherited})
	}
	return selected, nil
}

func (lookup *goSelector) members(ctx context.Context, receivers []*GoType) ([]goSelection, bool, error) {
	f, files, methods := *lookup.use, lookup.files, lookup.methods
	// A known receiver with no legal selector must never trigger a bare-name search.
	var known bool
	var roots []goSelection
	add := func(source Facts, shape *GoType, addressable bool, outer ir.TypeMapper) error {
		// A bare anonymous interface can lack a concrete declaration.
		if shape == nil || shape.Name == "" && shape.Kind == "" && !shape.Bound {
			return nil
		}
		known = true
		if shape.Kind == "struct" && shape.Target >= 0 {
			// An anonymous field owns its nested declarations and shares the
			// enclosing instance. It introduces no parameters or methods.
			root := goSelection{Ref: ir.DeclarationRef(source.Path, shape.Target), fieldsOnly: true, addressable: addressable || shape.Pointer || shape.Addressable}
			if lookup.project && len(outer) > 0 {
				root.frame = &outer[0]
			}
			roots = append(roots, root)
			return nil
		}
		for _, root := range goNamedTypeRefs(source, shape, files, methods.namespaces) {
			frame, err := lookup.bind(root, source.Path, shape, outer)
			if err != nil {
				return err
			}
			roots = append(roots, goSelection{Ref: root, frame: frame, addressable: addressable || shape.Pointer || shape.Addressable})
		}
		return nil
	}
	for _, hint := range receivers {
		if hint.Kind == "qualifier" {
			for _, ref := range methods.namespaces.Namespace(methods.namespaces.Roots[f.Path]).Members(hint.Name) {
				if !ref.IsDeclaration() || strings.HasSuffix(ref.Path, "_test.go") && !strings.HasSuffix(f.Path, "_test.go") {
					continue
				}
				owner := files[ref.Path]
				d := owner.Declarations[ref.Declaration]
				if d.Kind == "variable" && d.Parent < 0 {
					if err := add(owner, typeShape(d.Extension), true, nil); err != nil {
						return nil, false, err
					}
				}
			}
		}
		if !hint.projected() {
			if err := add(f, hint, false, nil); err != nil {
				return nil, false, err
			}
			continue
		}
		for _, value := range methods.receiverValues(f.Path, hint) {
			if err := add(files[value.Structural.Path], typeShape(value.Structural.Shape), hint.Addressable || hint.Pointer, value.Bindings); err != nil {
				return nil, false, err
			}
		}
	}
	var out []goSelection
	// Field projections can share a declaration but carry distinct arguments.
	// Final selections have no frame and collapse to declaration identity.
	type memberKey struct {
		Ref
		frame *ir.Substitution
	}
	unique := map[memberKey]int{}
	seen := map[goSelection]bool{}
	for _, root := range roots {
		if seen[root] {
			continue
		}
		seen[root] = true
		targets, err := lookup.selectMember(ctx, root)
		if err != nil {
			return nil, false, err
		}
		for _, target := range targets {
			// An ineligible pointer method still shadows deeper declarations.
			d := files[target.Path].Declarations[target.Declaration]
			if sig := typeShape(d.Extension); !target.addressable && sig != nil && sig.pointerReceiver {
				continue
			}
			key := memberKey{target.Ref, target.frame}
			if i, ok := unique[key]; ok {
				out[i].addressable = out[i].addressable || target.addressable
				out[i].inherited = out[i].inherited && target.inherited
				continue
			}
			if len(out) >= lookup.limit {
				return nil, false, ErrEdgeLimit
			}
			unique[key] = len(out)
			out = append(out, target)
		}
	}
	return out, known, nil
}

type goSelector struct {
	use   *Facts
	name  string
	files map[string]Facts

	methods *methodIndex
	limit   int
	project bool
}

// +spec=Only a unique shortest path promotes a member. Two paths to the same declaration are still ambiguous.
// +link=component://docs/frontend/README.md
func (s *goSelector) selectMember(ctx context.Context, root goSelection) ([]goSelection, error) {
	// Collapse repeated paths by type at each depth, keeping multiplicity even
	// when the paths differ in pointer access. Ignore deeper recursive embeds.
	type pathState struct {
		goSelection
		multiple bool
	}
	visited := map[Ref]bool{}
	level := map[Ref]pathState{root.Ref: {goSelection: root}}
	for len(level) > 0 {
		var found []goSelection
		next := map[Ref]pathState{}
		for current, state := range level {
			if visited[current] {
				continue
			}
			visited[current] = true
			matches, children, err := s.direct(ctx, state.goSelection)
			if err != nil {
				return nil, err
			}
			if len(matches) > 0 {
				if current == root.Ref {
					return matches, nil
				}
				if state.multiple || len(found) > 0 || len(matches) > 1 {
					return nil, nil
				}
				found = matches
			}
			for _, child := range children {
				_, duplicate := next[child.Ref]
				next[child.Ref] = pathState{goSelection: child, multiple: duplicate || state.multiple}
			}
		}
		if len(found) > 0 {
			return found, nil
		}
		level = next
	}
	return nil, nil
}

func (s *goSelector) visible(file string) bool {
	owner := s.files[file]
	return exported(s.name) || owner.Package == s.use.Package && path.Dir(owner.Path) == path.Dir(s.use.Path)
}

// Aliases and underlying types contribute at the current depth. Only
// crossing an embedded field advances the search to the next depth.
func (s *goSelector) direct(ctx context.Context, root goSelection) (matches, embedded []goSelection, err error) {
	type step struct {
		goSelection
		withMethods bool
	}
	queue := []step{{root, true}}
	seen := map[step]bool{}
	for head := 0; head < len(queue); head++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		item := queue[head]
		// Recursive aliases cannot introduce a fresh search path by changing arguments.
		key := item
		key.frame = nil
		if seen[key] {
			continue
		}
		seen[key] = true
		members := s.methods.namespaces.Namespace(item.Ref).Members(s.name)
		// +spec=Follow a bound name at the current embedding depth before
		// expanding Go type expressions. A direct name carries no type arguments.
		// +link=component://docs/frontend/go.md#go-成员选择
		if alias, ok := s.methods.namespaces.DirectTypeAlias(item.Ref); ok && len(members) == 0 {
			item.Ref, item.frame = alias.Ref, nil
			queue = append(queue, item)
			continue
		}
		owner := s.files[item.Path]
		decl := owner.Declarations[item.Declaration]
		for _, member := range members {
			if member.IsDeclaration() && s.files[member.Path].Declarations[member.Declaration].Kind == "field" && s.visible(member.Path) {
				matches = append(matches, goSelection{Ref: member, frame: item.frame, addressable: item.addressable})
			}
		}
		// Defined types retain underlying fields and interface methods, but
		// only aliases inherit concrete receiver methods.
		if !item.fieldsOnly && (item.withMethods || decl.Kind == "interface") {
			targets, err := s.methods.lookup(ctx, []Ref{item.Ref}, s.name, strings.HasSuffix(s.use.Path, "_test.go"), s.limit)
			if err != nil {
				return nil, nil, err
			}
			for _, target := range targets {
				if s.visible(target.Path) {
					matches = append(matches, goSelection{Ref: target.Ref, addressable: item.addressable, inherited: target.Inherited})
				}
			}
		}
		shape := typeShape(decl.Extension)
		if shape == nil || len(matches) > 0 {
			continue
		}
		for _, embed := range shape.Embedded {
			for _, child := range goNamedTypeRefs(owner, embed, s.files, s.methods.namespaces) {
				frame, err := s.bind(child, owner.Path, embed, item.mapper())
				if err != nil {
					return nil, nil, err
				}
				embedded = append(embedded, goSelection{Ref: child, frame: frame, addressable: item.addressable || embed.Pointer, fieldsOnly: item.fieldsOnly})
			}
		}
		for _, underlying := range goNamedTypeRefs(owner, shape, s.files, s.methods.namespaces) {
			frame, err := s.bind(underlying, owner.Path, shape, item.mapper())
			if err != nil {
				return nil, nil, err
			}
			next := goSelection{Ref: underlying, frame: frame, addressable: item.addressable || shape.Pointer, fieldsOnly: item.fieldsOnly || shape.Pointer && (decl.Kind != "type_alias" || !item.withMethods)}
			queue = append(queue, step{next, item.withMethods && decl.Kind == "type_alias"})
		}
	}
	return matches, embedded, nil
}
