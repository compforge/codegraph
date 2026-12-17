package golang

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/semantic"
)

// A selector may implicitly take the address of a variable or follow a pointer
// on its embedding path. Neither operation changes the declaration identity.
type goSelection struct {
	Ref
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
		// References and applications can carry different shape objects
		// for one selector. Solve and select the same occurrence once.
		seen := make(map[Span]bool)
		visit := func(at Span, name string, hints []*GoType) error {
			if seen[at] {
				return ctx.Err()
			}
			seen[at] = true
			return consume(f, at, name, hints)
		}
		for _, i := range m.graph.MemberUses[path] {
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
		for call := range f.CandidateCalls {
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

func members(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	methods := methodsFor(g)
	return methods.visitSelectors(ctx, paths, func(f Facts, at Span, name string, receivers []*GoType) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		selection, err := methods.selectMember(ctx, f, at, name, receivers, limit)
		if err != nil {
			return err
		}
		g.Selections[semantic.SourceLocation{Path: f.Path, Span: at}] = selection
		return nil
	})
}

// Selections are keyed by the selector token, including method values
// reached through aliases. A worklist evaluation may read a final selection
// but must not publish a provisional receiver.
func (m *methodIndex) selectMember(ctx context.Context, f Facts, at Span, name string, hints []*GoType, limit int) (semantic.Selection, error) {
	if s, ok := m.graph.Selections[semantic.SourceLocation{Path: f.Path, Span: at}]; ok {
		return s, nil
	}
	matches, known, err := goMembers(ctx, f, name, hints, m.graph.Scope.Files, m, limit)
	if err != nil {
		return semantic.Selection{}, err
	}
	selected := semantic.Selection{Known: known}
	for _, match := range matches {
		selected.Members = append(selected.Members, semantic.MethodTarget{BindingTarget: bindingTarget{Ref: match.Ref, Confidence: semantic.Constrained}, Inherited: match.inherited})
	}
	return selected, nil
}

func goMembers(ctx context.Context, f Facts, name string, receivers []*GoType, files map[string]Facts, methods *methodIndex, limit int) ([]goSelection, bool, error) {
	lookup := goSelector{use: &f, name: name, files: files, methods: methods, limit: limit}
	// A known receiver with no legal selector must never trigger a bare-name search.
	var known bool
	var roots []goSelection
	add := func(source Facts, shape *GoType, addressable bool) {
		known = true
		for _, root := range goNamedTypeRefs(source, shape, files, methods.namespaces) {
			roots = append(roots, goSelection{Ref: root, addressable: addressable || shape.Pointer || shape.Addressable})
		}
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
					add(owner, typeShape(d.Extension), true)
				}
			}
		}
		if !hint.projected() {
			add(f, hint, false)
			continue
		}
		for _, value := range methods.receiverValues(f.Path, hint) {
			add(files[value.Structural.Path], typeShape(value.Structural.Shape), hint.Addressable || hint.Pointer)
		}
	}
	var out []goSelection
	unique := map[Ref]int{}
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
			if !target.addressable && d.Method != nil && len(d.Method.Receiver) == 1 && d.Method.Receiver[0].Pointer {
				continue
			}
			if i, ok := unique[target.Ref]; ok {
				out[i].addressable = out[i].addressable || target.addressable
				out[i].inherited = out[i].inherited && target.inherited
				continue
			}
			if len(out) >= limit {
				return nil, false, ErrEdgeLimit
			}
			unique[target.Ref] = len(out)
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
}

// +spec=Only a unique shortest path promotes a member. Two paths to the same declaration are still ambiguous.
// +link=component://docs/languages.md
func (s *goSelector) selectMember(ctx context.Context, root goSelection) ([]goSelection, error) {
	// Collapse repeated paths by type at each depth, keeping multiplicity even
	// when the paths differ in pointer access. Ignore deeper recursive embeds.
	type pathState struct{ addressable, multiple, fieldsOnly bool }
	visited := map[Ref]bool{}
	level := map[Ref]pathState{root.Ref: {addressable: root.addressable}}
	for len(level) > 0 {
		var found []goSelection
		next := map[Ref]pathState{}
		for current, state := range level {
			if visited[current] {
				continue
			}
			visited[current] = true
			matches, children, err := s.direct(ctx, goSelection{Ref: current, addressable: state.addressable, fieldsOnly: state.fieldsOnly})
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
				next[child.Ref] = pathState{addressable: child.addressable, multiple: duplicate || state.multiple, fieldsOnly: child.fieldsOnly}
			}
		}
		if len(found) > 0 {
			return found, nil
		}
		level = next
	}
	return nil, nil
}

func (s *goSelector) visible(target Ref) bool {
	owner := s.files[target.Path]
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
		if seen[item] {
			continue
		}
		seen[item] = true
		owner := s.files[item.Path]
		decl := owner.Declarations[item.Declaration]
		for _, member := range s.methods.namespaces.Namespace(item.Ref).Members(s.name) {
			if member.IsDeclaration() && s.files[member.Path].Declarations[member.Declaration].Kind == "field" && s.visible(member) {
				matches = append(matches, goSelection{Ref: member, addressable: item.addressable})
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
				if s.visible(target.Ref) {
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
				embedded = append(embedded, goSelection{Ref: child, addressable: item.addressable || embed.Pointer, fieldsOnly: item.fieldsOnly})
			}
		}
		for _, underlying := range goNamedTypeRefs(owner, shape, s.files, s.methods.namespaces) {
			next := goSelection{Ref: underlying, addressable: item.addressable || shape.Pointer, fieldsOnly: item.fieldsOnly || shape.Pointer && (decl.Kind != "type_alias" || !item.withMethods)}
			queue = append(queue, step{next, item.withMethods && decl.Kind == "type_alias"})
		}
	}
	return matches, embedded, nil
}
