package golang

import (
	"context"
	"go/types"

	"github.com/compforge/codegraph/internal/ir"
)

func (c *checker) dispatchCallbacks(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	ns := &NamespaceIndex{Index: g.Index, names: g.Names}
	r := callbackResolver{
		ctx: ctx, graph: g, applications: c.applications,
		owners:   make(map[ir.SourceLocation]ir.Ref),
		unsafe:   make(map[ir.SourceLocation]bool),
		resolved: make(map[callbackRead][]ir.UseBinding),
	}
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for span, obj := range f.Values.Literals {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := g.ChargeFlow(1 + len(obj.Fields)); err != nil {
				return err
			}
			site := ir.SourceLocation{Path: path, Span: span}
			var refs []Ref
			if t := c.literals[site]; t != nil {
				if _, ok := t.Underlying().(*types.Struct); !ok {
					continue
				}
				if ref := c.typeIdentity(t).Symbol.Anchor; ref.IsDeclaration() {
					refs = []Ref{ref}
				}
			}
			if len(refs) == 0 {
				refs = goNamedTypeRefs(f, typeShape(obj.Shape), g.Scope.Files, ns)
			}
			if len(refs) == 1 && completeStruct(g, refs[0], obj) {
				r.owners[site] = refs[0]
			}
		}
		for source, uses := range f.Values.ReceiverUses {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := g.ChargeFlow(len(uses)); err != nil {
				return err
			}
			for _, use := range uses {
				if _, ok := directField(g, ir.SourceLocation{Path: path, Span: use}); !ok {
					r.unsafe[ir.SourceLocation{Path: path, Span: source}] = true
					break
				}
			}
		}
		for _, expr := range f.Values.Values {
			if err := ctx.Err(); err != nil {
				return err
			}
			if expr.Op != ir.MethodResult && expr.Op != ir.MemberValue {
				continue
			}
			at := ir.SourceLocation{Path: path, Span: expr.Selector}
			field, ok := directField(g, at)
			if !ok {
				continue
			}
			decl := g.Scope.Files[field.Path].Declarations[field.Declaration]
			callable := false
			if sel := c.selected[at]; sel != nil && validType(sel.Type()) {
				// A type parameter may be forwarded before its consuming
				// application establishes callability.
				_, parameter := types.Unalias(sel.Type()).(*types.TypeParam)
				callable = parameter || signatureOf(sel.Type()) != nil
			} else {
				callable = functionField(g.Scope.Files[field.Path], typeShape(decl.Extension), g.Scope.Files, ns)
			}
			if callable {
				r.owners[at] = ir.DeclarationRef(field.Path, decl.Parent)
			}
		}
	}
	return r.dispatch(paths, limit)
}

// A keyed literal may initialize an embedded field itself, but not
// a member promoted from it. Both kinds of direct fields are indexed.
func completeStruct(g *ir.Graph, owner ir.Ref, obj ir.ObjectLiteral) bool {
	decls := g.Scope.Files[owner.Path].Declarations
	if decls[owner.Declaration].Kind != "struct" {
		return false
	}
	ns := g.Index.Namespace(owner)
	for name := range obj.Fields {
		members := ns.Members(name)
		if len(members) != 1 || !members[0].IsDeclaration() || members[0].Path != owner.Path {
			return false
		}
		d := decls[members[0].Declaration]
		if d.Kind != "field" || d.Parent != owner.Declaration {
			return false
		}
	}
	return true
}

func functionField(f Facts, shape *GoType, files map[string]Facts, ns *NamespaceIndex) bool {
	if shape == nil || shape.Pointer {
		return false
	}
	if shape.Kind == "function" {
		return true
	}
	refs := goNamedTypeRefs(f, shape, files, ns)
	if len(refs) != 1 {
		return false
	}
	typ := typeShape(files[refs[0].Path].Declarations[refs[0].Declaration].Extension)
	return typ != nil && typ.Kind == "function" && !typ.Pointer
}

func directField(g *ir.Graph, at ir.SourceLocation) (ir.Ref, bool) {
	members := g.Selections[at].Members
	if len(members) != 1 || members[0].Inherited {
		return ir.Ref{}, false
	}
	ref := members[0].Ref
	decl := g.Scope.Files[ref.Path].Declarations[ref.Declaration]
	return ref, decl.Kind == "field" && decl.Parent >= 0
}

func goNamedTypeRefs(source ir.Facts, hint *GoType, files map[string]ir.Facts, ns *NamespaceIndex) []Ref {
	if hint == nil || hint.Name == "" {
		return nil
	}
	if hint.Bound {
		if hint.Target >= 0 {
			return []Ref{ir.SourceRef(source.Path, hint.Target)}
		}
		return nil
	}
	if names := ns.names[ir.SourceLocation{Path: source.Path, Span: hint.Site}].Targets; len(names) == 1 && ns.Entities[names[0].Ref].IsType() {
		return []Ref{names[0].Ref}
	}
	var out []Ref
	for _, target := range goTypeTargets(source, hint.Name, hint.Module, files, ns) {
		out = append(out, target.Ref)
	}
	return out
}
