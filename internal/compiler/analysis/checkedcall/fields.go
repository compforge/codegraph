package checkedcall

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

func DispatchCallbacks(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	r := callbackSources{
		ctx: ctx, graph: g,
		owners: make(map[ir.SourceLocation]ir.Ref),
		unsafe: make(map[ir.SourceLocation]bool),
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
			if owner, ok := g.Resolution.Inputs.Checked.LiteralTypes[site]; ok && completeStruct(g, owner, obj) {
				r.owners[site] = owner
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
				if _, ok := g.DirectField(ir.SourceLocation{Path: path, Span: use}); !ok {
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
			field, ok := g.DirectField(at)
			if !ok || g.Resolution.Inputs.Checked.CallableFields[at] != field {
				continue
			}
			decl := g.Scope.Files[field.Path].Declarations[field.Declaration]
			r.owners[at] = ir.DeclarationRef(field.Path, decl.Parent)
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
