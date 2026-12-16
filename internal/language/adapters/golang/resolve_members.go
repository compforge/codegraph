package golang

import (
	"context"
	"path"
	"strings"
)

// A selector may implicitly take the address of a variable or follow a pointer
// on its embedding path. Neither operation changes the declaration identity.
type goSelection struct {
	Ref
	addressable bool
	inherited   bool
	fieldsOnly  bool // selections through a defined pointer type cannot denote methods
}

func goMembers(ctx context.Context, f Facts, name string, receivers []*GoType, files map[string]Facts, module string, methods *methodIndex, limit int) ([]goSelection, bool, error) {
	lookup := goSelector{use: &f, name: name, files: files, module: module, methods: methods, limit: limit}
	// A known receiver with no legal selector must never trigger a bare-name search.
	var known bool
	var roots []goSelection
	add := func(source Facts, shape *GoType, addressable bool) {
		known = true
		for _, root := range goNamedTypeRefs(source, shape, files, module, methods) {
			roots = append(roots, goSelection{Ref: root, addressable: addressable || shape.Pointer || shape.Addressable})
		}
	}
	for _, hint := range receivers {
		if !hint.projected() {
			add(f, hint, false)
			continue
		}
		values, err := goReceiverValues(ctx, f, hint, files, module, methods, limit)
		if err != nil {
			return nil, false, err
		}
		for _, value := range values {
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
	use     *Facts
	name    string
	files   map[string]Facts
	module  string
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
			for _, child := range goNamedTypeRefs(owner, embed, s.files, s.module, s.methods) {
				embedded = append(embedded, goSelection{Ref: child, addressable: item.addressable || embed.Pointer, fieldsOnly: item.fieldsOnly})
			}
		}
		for _, underlying := range goNamedTypeRefs(owner, shape, s.files, s.module, s.methods) {
			next := goSelection{Ref: underlying, addressable: item.addressable || shape.Pointer, fieldsOnly: item.fieldsOnly || shape.Pointer && (decl.Kind != "type_alias" || !item.withMethods)}
			queue = append(queue, step{next, item.withMethods && decl.Kind == "type_alias"})
		}
	}
	return matches, embedded, nil
}
