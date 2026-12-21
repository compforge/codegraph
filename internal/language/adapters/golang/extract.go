package golang

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"

	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

func enrichGo(f *Facts, tree *gts.Tree, facts canopy.FactSet) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, f.Path, f.Source, parser.ParseComments)
	if err != nil {
		return err
	}
	offset := func(p token.Pos) int { return fset.Position(p).Offset }
	// Nested calls may share a start offset; their full spans identify them.
	callNodes := make(map[Span]*ast.CallExpr, len(f.Calls))
	for _, call := range f.Calls {
		callNodes[call.Span] = nil
	}
	before := len(f.Calls)
	expressions := map[Span]ast.Expr{}
	parameters := map[*ast.Object]*ir.TypeParameter{}
	ast.Inspect(file, func(n ast.Node) bool {
		if e, ok := n.(ast.Expr); ok {
			expressions[Span{Start: offset(e.Pos()), End: offset(e.End())}] = e
		}
		if spec, ok := n.(*ast.TypeSpec); ok && spec.TypeParams != nil {
			owner := ir.SourceLocation{Path: f.Path, Span: Span{Start: offset(spec.Name.Pos()), End: offset(spec.Name.End())}}
			slot := 0
			for _, field := range spec.TypeParams.List {
				for _, id := range field.Names {
					if id.Obj != nil {
						parameters[id.Obj] = &ir.TypeParameter{Owner: owner, Slot: slot}
					}
					slot++
				}
			}
		}
		if fn, ok := n.(*ast.FuncLit); ok {
			// +spec=A Go function literal owns its body calls and its func keyword anchors navigation.
			start := offset(fn.Pos())
			f.Declarations = append(f.Declarations, Declaration{
				Kind: "function", Name: "func", NameSpan: Span{Start: start, End: start + len("func")},
				Span:          Span{Start: start, End: offset(fn.End())},
				SignatureSpan: Span{Start: start, End: offset(fn.Type.End())},
			})
		}
		if c, ok := n.(*ast.CallExpr); ok {
			at := Span{Start: offset(c.Pos()), End: offset(c.End())}
			// +tmp=Canopy skips single-argument Go applications parsed as
			// conversions in value position. Retire this join once FactCalls
			// emits those ambiguous applications. Binding decides their role.
			// +link=component://docs/languages.md#go
			if _, present := callNodes[at]; !present {
				if _, args := goTypeApplication(c.Fun); len(args) > 0 {
					f.Calls = append(f.Calls, Call{Span: at})
				}
			}
			callNodes[at] = c
		}
		return true
	})
	if len(f.Calls) != before {
		slices.SortStableFunc(f.Calls, func(a, b Call) int {
			if a.Start != b.Start {
				return a.Start - b.Start
			}
			return b.End - a.End
		})
	}
	syntax.Declarations(f, facts)
	syntax.CaptureSignatures(f, tree)
	attachGoDocumentation(f, file, fset)
	embedded := map[int]bool{}
	for _, d := range facts.Declarations {
		if d.Embedded && d.Kind == "field" {
			embedded[int(d.NameStartByte)] = true
		}
	}
	// Graph locations retain distinct per-name identities for Go siblings.
	for i := range f.Declarations {
		d := &f.Declarations[i]
		if _, literal := expressions[d.Span].(*ast.FuncLit); literal && d.Kind == "function" {
			f.RecordFunctionLiteral(i)
		}
		if d.Kind == "field" && !embedded[d.NameSpan.Start] || d.Kind == "variable" || d.Kind == "constant" {
			d.Start = d.NameSpan.Start
		}
	}
	for i := range f.Calls {
		c := &f.Calls[i]
		n := callNodes[c.Span]
		if n == nil {
			c.Blocked = true
			continue
		}
		fun, args := goTypeApplication(ast.Unparen(n.Fun))
		for _, arg := range args {
			c.TypeArguments = append(c.TypeArguments, Span{Start: offset(arg.Pos()), End: offset(arg.End())})
		}
		switch x := fun.(type) {
		case *ast.FuncLit:
			start := offset(x.Pos())
			c.Name, c.Receiver, c.Blocked = "func", "", true
			c.NameSpan = Span{Start: start, End: start + len("func")}
			c.CalleeExpression = Span{Start: start, End: offset(x.End())}
		case *ast.Ident:
			c.NameSpan = Span{Start: offset(x.Pos()), End: offset(x.End())}
			c.Name = x.Name
			c.Receiver = ""
			if x.Obj != nil {
				_, function := x.Obj.Decl.(*ast.FuncDecl)
				c.Blocked = !function
			} else if obj := types.Universe.Lookup(x.Name); obj != nil {
				c.Builtin = true
			}
		case *ast.SelectorExpr:
			c.NameSpan = Span{Start: offset(x.Sel.Pos()), End: offset(x.Sel.End())}
			c.Name = x.Sel.Name
			if recv, ok := x.X.(*ast.Ident); ok {
				c.Receiver = recv.Name
				c.Blocked = recv.Obj != nil
			} else {
				c.Blocked = true
			}
		default:
			// The last selector inside a computed operand (including a function
			// literal) cannot classify the enclosing application.
			c.CalleeExpression = Span{Start: offset(n.Fun.Pos()), End: offset(n.Fun.End())}
			c.Blocked = true
		}
	}
	assignments := goAssignments(file, fset, f.Imports)
	describe := goTypeDescriber(f, fset, parameters)
	callbacks := enrichGoCallTargets(f, callNodes, assignments, describe, facts.CallArguments, expressions)
	applyGoSignatures(f, facts.Signatures, expressions, describe, callbacks)
	recordLiteralParameters(f, expressions, assignments, callbacks)
	extractGoReferences(f, file, fset, assignments, describe)
	// Attach Canopy's embedded fields to their declaring struct, keeping
	// the same bound type shape used for explicit field access.
	if len(embedded) > 0 {
		structs := map[Span]*GoType{}
		for _, d := range f.Declarations {
			if shape := typeShape(d.Extension); shape != nil && shape.Kind == "struct" {
				structs[d.Span] = shape
			}
		}
		for _, d := range f.Declarations {
			if d.Kind == "field" && embedded[d.NameSpan.Start] {
				if owner := structs[d.ContainerSpan]; owner != nil {
					owner.Embedded = append(owner.Embedded, typeShape(d.Extension))
				}
			}
		}
	}
	extractGoTypeRelations(f, facts.Declarations, file, fset, expressions)
	return nil
}

func comments(group *ast.CommentGroup, fset *token.FileSet) []Comment {
	if group == nil {
		return nil
	}
	var out []Comment
	for _, c := range group.List {
		base := fset.Position(c.Pos()).Offset
		out = append(out, syntax.ParseMarkers(c.Text, base)...)
	}
	return out
}
