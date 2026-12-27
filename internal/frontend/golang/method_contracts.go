package golang

import (
	"context"
	"go/types"
	"strings"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func (c *checker) methodSet(t types.Type) *types.MethodSet {
	if set := c.methodSets[t]; set != nil {
		return set
	}
	set := types.NewMethodSet(t)
	c.methodSets[t] = set
	return set
}

// +spec=Only ordinary nonempty interface method sets admit a structural
// contract. A missing embedding can hide further requirements.
// +link=component://docs/frontend/go.md#语言能力与限制
func (c *checker) contract(t types.Type) *types.Interface {
	if !validType(t) || c.ambiguousType(t) {
		return nil
	}
	iface, ok := t.Underlying().(*types.Interface)
	if !ok || iface.Empty() || !iface.IsMethodSet() {
		return nil
	}
	seen := map[*types.Interface]bool{}
	var complete func(*types.Interface) bool
	complete = func(i *types.Interface) bool {
		if seen[i] {
			return true
		}
		seen[i] = true
		for base := range i.EmbeddedTypes() {
			b, ok := base.Underlying().(*types.Interface)
			if !ok || c.ambiguousType(base) || !complete(b) {
				return false
			}
		}
		return true
	}
	if !complete(iface) {
		return nil
	}
	return iface
}

func (c *checker) declaredType(ref Ref) *types.Named {
	obj, ok := c.defs[ref].(*types.TypeName)
	if !ok || obj.IsAlias() {
		return nil
	}
	named, ok := obj.Type().(*types.Named)
	if !ok || named.TypeParams().Len() != 0 || !validType(named) {
		return nil
	}
	return named
}

func (c *checker) contracts(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	type contract struct {
		ref   Ref
		iface *types.Interface
	}
	interfaces := map[Ref][]contract{}
	var owners []Ref
	for _, p := range paths {
		root := g.Index.Roots[p]
		for i, d := range g.Scope.Files[p].Declarations {
			if err := ctx.Err(); err != nil {
				return err
			}
			if d.Parent >= 0 {
				continue
			}
			ref := ir.DeclarationRef(p, i)
			t := c.declaredType(ref)
			if t == nil {
				continue
			}
			if iface := c.contract(t); iface != nil {
				interfaces[root] = append(interfaces[root], contract{ref, iface})
			} else if !types.IsInterface(t) {
				owners = append(owners, ref)
			}
		}
	}
	var edges []Edge
	seen := map[ir.MethodImplementation]bool{}
	for _, owner := range owners {
		t := c.declaredType(owner)
		ptr := types.NewPointer(t)
		for _, want := range interfaces[g.Index.Roots[owner.Path]] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !strings.HasSuffix(owner.Path, "_test.go") && strings.HasSuffix(want.ref.Path, "_test.go") {
				continue
			}
			// Test and production views have distinct type identities. Compare
			// both operands in the owner's view.
			iface := want.iface
			if t.Obj().Pkg() != c.defs[want.ref].Pkg() {
				obj := t.Obj().Pkg().Scope().Lookup(c.defs[want.ref].Name())
				if obj == nil || c.ambiguous[obj] || c.decls[obj.Pos()] != want.ref {
					continue
				}
				iface = c.contract(obj.Type())
				if iface == nil {
					continue
				}
			}
			actual, basis := types.Type(t), "value_method_set"
			if !types.Implements(actual, iface) {
				actual, basis = ptr, "pointer_method_set"
			}
			pairs, quality := c.match(actual, iface)
			if quality == "" {
				continue
			}
			if quality == ir.Speculative {
				basis = "method_name_set"
			}
			if len(edges) >= limit {
				return ErrEdgeLimit
			}
			edges = append(edges, g.Index.ContractEdge(owner, want.ref, "implements", basis, quality))
			for _, pair := range pairs {
				if seen[pair] {
					continue
				}
				seen[pair] = true
				if len(edges) >= limit {
					return ErrEdgeLimit
				}
				edges = append(edges, g.Index.ContractEdge(pair.Implementation, pair.Requirement, "implements", "method_signature", quality))
			}
		}
	}
	return g.RecordRelations(edges, nil, ctx.Err())
}

// +spec=Publish a complete set of declaration pairs or none. Invalid
// operands can compare identical under SDK error recovery, so a signature
// with holes supports at most a type-level candidate.
// +link=component://docs/frontend/go.md#语言能力与限制
func (c *checker) match(actual types.Type, iface *types.Interface) ([]ir.MethodImplementation, ir.Confidence) {
	set := c.methodSet(actual)
	var pairs []ir.MethodImplementation
	partial := false
	for required := range iface.Methods() {
		if c.ctx.Err() != nil {
			return nil, ""
		}
		sel := set.Lookup(required.Pkg(), required.Name())
		if sel == nil {
			return nil, ""
		}
		fn := sel.Obj().(*types.Func)
		got := c.decls[fn.Origin().Pos()]
		if !got.IsDeclaration() || c.ambiguous[fn.Origin()] {
			return nil, ""
		}
		for _, origin := range c.interfaceMethods(iface, required) {
			want := c.decls[origin.Origin().Pos()]
			if !want.IsDeclaration() || c.ambiguous[origin.Origin()] {
				return nil, ""
			}
			a, b := fn.Signature(), origin.Signature()
			if c.incomplete(a) || c.incomplete(b) {
				if !c.possible(a, b) {
					return nil, ""
				}
				partial = true
			} else if !types.Identical(a, b) {
				return nil, ""
			}
			if got != want {
				pairs = append(pairs, ir.MethodImplementation{Requirement: want, Implementation: got, TestOnly: strings.HasSuffix(got.Path, "_test.go")})
			}
		}
	}
	if partial {
		return nil, ir.Speculative
	}
	if !types.Implements(actual, iface) {
		return nil, ""
	}
	return pairs, ir.Constrained
}

// Recovery checks only the facts that survive a hole. A known mismatch
// anywhere else rules out even the speculative type edge.
func (c *checker) possible(a, b *types.Signature) bool {
	if a.Variadic() != b.Variadic() {
		return false
	}
	for _, slots := range [][2]*types.Tuple{{a.Params(), b.Params()}, {a.Results(), b.Results()}} {
		x, y := slots[0], slots[1]
		if x.Len() != y.Len() {
			return false
		}
		for i := range x.Len() {
			l, r := x.At(i).Type(), y.At(i).Type()
			if !c.possibleSlot(l, r) {
				return false
			}
		}
	}
	return true
}

// Only recurse through a partially known container. Its other operands
// can still disprove a match, e.g. map[int]Missing vs map[string]Missing.
func (c *checker) possibleSlot(a, b types.Type) bool {
	if !validType(a) || !validType(b) || types.Identical(a, b) {
		return true
	}
	if !c.incomplete(a) && !c.incomplete(b) {
		return false
	}
	b = types.Unalias(b)
	switch x := types.Unalias(a).(type) {
	case *types.Named:
		y, ok := b.(*types.Named)
		if !ok || x.Origin() != y.Origin() || x.TypeArgs().Len() != y.TypeArgs().Len() {
			return false
		}
		for i := range x.TypeArgs().Len() {
			if !c.possibleSlot(x.TypeArgs().At(i), y.TypeArgs().At(i)) {
				return false
			}
		}
		return true
	case *types.Struct:
		y, ok := b.(*types.Struct)
		if !ok || x.NumFields() != y.NumFields() {
			return false
		}
		for i := range x.NumFields() {
			l, r := x.Field(i), y.Field(i)
			if l.Id() != r.Id() || l.Embedded() != r.Embedded() || x.Tag(i) != y.Tag(i) || !c.possibleSlot(l.Type(), r.Type()) {
				return false
			}
		}
		return true
	case *types.Map:
		y, ok := b.(*types.Map)
		return ok && c.possibleSlot(x.Key(), y.Key()) && c.possibleSlot(x.Elem(), y.Elem())
	case *types.Array:
		y, ok := b.(*types.Array)
		return ok && x.Len() == y.Len() && c.possibleSlot(x.Elem(), y.Elem())
	case *types.Slice:
		y, ok := b.(*types.Slice)
		return ok && c.possibleSlot(x.Elem(), y.Elem())
	case *types.Pointer:
		y, ok := b.(*types.Pointer)
		return ok && c.possibleSlot(x.Elem(), y.Elem())
	case *types.Chan:
		y, ok := b.(*types.Chan)
		return ok && x.Dir() == y.Dir() && c.possibleSlot(x.Elem(), y.Elem())
	case *types.Signature:
		y, ok := b.(*types.Signature)
		return ok && c.possible(x, y)
	}
	return false
}

func (c *checker) incomplete(t types.Type) bool {
	open, invalid := c.typeGaps(t)
	return open || invalid
}

// Type identity stops at a named declaration and its applied operands.
// A type parameter keeps inference open. Continue walking its siblings
// since anonymous containers and function types can hide invalid types.
func (c *checker) typeGaps(t types.Type) (open, invalid bool) {
	seen := map[types.Type]bool{}
	var missing func(types.Type) bool
	missing = func(t types.Type) bool {
		if !validType(t) {
			return true
		}
		t = types.Unalias(t)
		if seen[t] {
			return false
		}
		seen[t] = true
		switch x := t.(type) {
		case *types.Named:
			if c.ambiguous[x.Obj()] || x.TypeArgs().Len() != x.TypeParams().Len() {
				return true
			}
			for arg := range x.TypeArgs().Types() {
				if missing(arg) {
					return true
				}
			}
		case *types.TypeParam:
			open = true
		case *types.Union:
			for i := range x.Len() {
				if missing(x.Term(i).Type()) {
					return true
				}
			}
		case *types.Map:
			return missing(x.Key()) || missing(x.Elem())
		case interface{ Elem() types.Type }:
			return missing(x.Elem())
		case *types.Struct:
			for field := range x.Fields() {
				if missing(field.Type()) {
					return true
				}
			}
		case *types.Interface:
			for m := range x.Methods() {
				if missing(m.Type()) {
					return true
				}
			}
			for base := range x.EmbeddedTypes() {
				if missing(base) {
					return true
				}
			}
		case *types.Signature:
			for _, slots := range []*types.Tuple{x.Params(), x.Results()} {
				for v := range slots.Variables() {
					if missing(v.Type()) {
						return true
					}
				}
			}
		}
		return false
	}
	invalid = missing(t)
	return open, invalid
}
