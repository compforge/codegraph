package golang

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
)

func goMemberReferenceTargets(ctx context.Context, f analysis.Facts, ref analysis.Reference, files map[string]analysis.Facts, module string, methods *methodIndex, limit int) ([]Ref, error) {
	lookup := goSelector{use: &f, name: ref.Name, files: files, module: module, methods: methods, limit: limit}
	var roots []Ref
	for _, hint := range usage(ref.Extension).Receivers {
		if !hint.projected() {
			roots = append(roots, goNamedTypeRefs(f, hint, files, module, methods)...)
			continue
		}
		values, err := goReceiverValues(ctx, f, hint, files, module, methods, limit)
		if err != nil {
			return nil, err
		}
		for _, value := range values {
			source := files[value.Structural.Path]
			roots = append(roots, goNamedTypeRefs(source, typeShape(value.Structural.Shape), files, module, methods)...)
		}
	}
	var out []Ref
	unique := map[Ref]bool{}
	seen := map[Ref]bool{}
	for _, root := range roots {
		if seen[root] {
			continue
		}
		seen[root] = true
		targets, err := lookup.selectMember(ctx, root)
		if err != nil {
			return nil, err
		}
		for _, target := range targets {
			if unique[target] {
				continue
			}
			if len(out) >= limit {
				return nil, ErrEdgeLimit
			}
			unique[target] = true
			out = append(out, target)
		}
	}
	return out, nil
}

type goSelector struct {
	use     *Facts
	name    string
	files   map[string]Facts
	module  string
	methods *methodIndex
	limit   int
}

// +spec=Only a unique shortest embedding path can promote a field. Two paths to the same field are still ambiguous.
// +link=component://docs/languages.md
func (s *goSelector) selectMember(ctx context.Context, root Ref) ([]Ref, error) {
	direct, embedded, err := s.direct(ctx, root)
	if err != nil || len(direct) > 0 || len(embedded) == 0 {
		return direct, err
	}

	// Record multiplicity instead of enumerating paths. A recursive pointer
	// may reach a type again, but never at a shallower depth.
	visited := map[Ref]bool{root: true}
	level := map[Ref]bool{}
	for _, child := range embedded {
		_, duplicate := level[child]
		level[child] = duplicate
	}
	for len(level) > 0 {
		var found []Ref
		next := map[Ref]bool{}
		for current, multiple := range level {
			if visited[current] {
				continue
			}
			visited[current] = true
			matches, children, err := s.direct(ctx, current)
			if err != nil {
				return nil, err
			}
			if len(matches) > 0 {
				// Methods block deeper fields. Their promotion requires method-set
				// and addressability evidence, so do not infer a method target here.
				if multiple || len(found) > 0 || len(matches) > 1 || s.files[matches[0].Path].Declarations[matches[0].Declaration].Kind != "field" {
					return nil, nil
				}
				found = matches
			}
			for _, child := range children {
				_, duplicate := next[child]
				next[child] = duplicate || multiple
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
func (s *goSelector) direct(ctx context.Context, root Ref) (matches, embedded []Ref, err error) {
	type step struct {
		typ         Ref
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
		owner := s.files[item.typ.Path]
		decl := owner.Declarations[item.typ.Declaration]
		for _, member := range s.methods.namespaces.Namespace(item.typ).Members(s.name) {
			if member.IsDeclaration() && s.files[member.Path].Declarations[member.Declaration].Kind == "field" && s.visible(member) {
				matches = append(matches, member)
			}
		}
		// Defined types retain underlying fields and interface methods, but
		// only aliases inherit concrete receiver methods.
		if item.withMethods || decl.Kind == "interface" {
			targets, err := s.methods.lookup(ctx, []Ref{item.typ}, s.name, strings.HasSuffix(s.use.Path, "_test.go"), s.limit)
			if err != nil {
				return nil, nil, err
			}
			for _, target := range targets {
				if s.visible(target.Ref) {
					matches = append(matches, target.Ref)
				}
			}
		}
		shape := typeShape(decl.Extension)
		if shape == nil || len(matches) > 0 {
			continue
		}
		for _, embed := range shape.Embedded {
			embedded = append(embedded, goNamedTypeRefs(owner, embed, s.files, s.module, s.methods)...)
		}
		if shape.Name != "" {
			for _, underlying := range goNamedTypeRefs(owner, shape, s.files, s.module, s.methods) {
				queue = append(queue, step{underlying, item.withMethods && decl.Kind == "type_alias"})
			}
		}
	}
	return matches, embedded, nil
}
