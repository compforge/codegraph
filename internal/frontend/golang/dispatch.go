package golang

import (
	"context"
	"go/types"

	"github.com/compforge/codegraph/internal/ir"
)

func (c *checker) projectFields(ctx context.Context, g *ir.Graph, f Facts, ns *NamespaceIndex) error {
	path := f.Path
	if f.Values == nil {
		return nil
	}
	for span, obj := range f.Values.Literals {
		if err := ctx.Err(); err != nil {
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
		if len(refs) == 1 {
			g.Resolution.Inputs.Checked.LiteralTypes[site] = refs[0]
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
			g.Resolution.Inputs.Checked.CallableFields[at] = field
		}
	}
	return ctx.Err()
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
	if names := ns.names.At(ir.SourceLocation{Path: source.Path, Span: hint.Site}).Targets; len(names) == 1 && ns.Nodes[names[0].Ref].IsType() {
		return []Ref{names[0].Ref}
	}
	var out []Ref
	for _, target := range goTypeTargets(source, hint.Name, hint.Module, files, ns) {
		out = append(out, target.Ref)
	}
	return out
}
