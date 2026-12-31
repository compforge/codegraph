package golang

import (
	"go/ast"
	"go/token"
	"go/types"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

func predeclaredNames(f *Facts) *ir.PredeclaredNames {
	if f.Predeclared == nil {
		f.Predeclared = &ir.PredeclaredNames{}
	}
	return f.Predeclared
}

func extractGo(f *Facts, file *ast.File, fset *token.FileSet) {
	b := goAssignments(file, fset)
	parameters := map[*ast.Object]*ir.TypeParameter{}
	functions := map[Span]functionSyntax{}
	var calls []*ast.CallExpr
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.GenDecl:
			b.declareSpecs(f, n, parameters, functions)
		case *ast.FuncDecl:
			d := Declaration{Name: n.Name.Name, Kind: "function", Span: b.at(n), NameSpan: b.at(n.Name), SignatureSpan: b.at(n.Type), Entrypoint: goEntrypoint(f.Package, n)}
			fn := functionSyntax{signature: n.Type}
			if n.Recv != nil {
				d.Kind = "method"
				if len(n.Recv.List) > 0 {
					d.Receiver, _ = goTypeHint(n.Recv.List[0].Type)
					_, fn.pointer = ast.Unparen(n.Recv.List[0].Type).(*ast.StarExpr)
				}
			}
			functions[d.NameSpan] = fn
			b.declare(f, d, n.Doc)
		case *ast.FuncLit:
			// +spec=A Go function literal owns its body calls and its func keyword anchors navigation.
			at := b.at(n)
			name := Span{Start: at.Start, End: at.Start + len("func")}
			functions[name] = functionSyntax{signature: n.Type, literal: true}
			f.Declarations = append(f.Declarations, Declaration{Name: "func", Kind: "function", Span: at, NameSpan: name, SignatureSpan: b.at(n.Type)})
		case *ast.CallExpr:
			// Conversions with explicit composite type syntax have no callable name.
			switch ast.Unparen(n.Fun).(type) {
			case *ast.ArrayType, *ast.ChanType, *ast.FuncType, *ast.InterfaceType, *ast.MapType, *ast.StructType:
				return true
			}
			calls = append(calls, n)
		}
		return true
	})
	f.Calls = make([]Call, len(calls))
	for i, n := range calls {
		f.Calls[i] = b.call(n)
	}
	syntax.AssignDeclarationParents(f.Declarations, f.Language)
	for i := range f.Declarations {
		d := &f.Declarations[i]
		if d.Parent < 0 && d.Receiver == "" && types.Universe.Lookup(d.Name) != nil {
			names := predeclaredNames(f)
			names.Shadows = append(names.Shadows, i)
		}
		if functions[d.NameSpan].literal {
			f.RecordFunctionLiteral(i)
		}
	}
	describe := goTypeDescriber(f, fset, parameters)
	b.receivers = extractGoReferences(f, file, fset, b, describe)
	callbacks := enrichGoCallTargets(f, calls, b, describe)
	b.applySignatures(f, functions, describe, callbacks)
	extractGoTypeRelations(f, file, fset)
	syntax.LinkCallees(f)
}

func (b goBindings) call(n *ast.CallExpr) Call {
	c := Call{Span: b.at(n)}
	fun, args := goTypeApplication(ast.Unparen(n.Fun))
	for _, arg := range args {
		c.TypeArguments = append(c.TypeArguments, b.at(arg))
	}
	switch x := fun.(type) {
	case *ast.FuncLit:
		c.Name, c.Blocked = "func", true
		c.CalleeExpression = b.at(x)
		c.NameSpan = Span{Start: c.CalleeExpression.Start, End: c.CalleeExpression.Start + len("func")}
	case *ast.Ident:
		c.NameSpan = b.at(x)
		c.Name = x.Name
		if x.Obj != nil {
			_, function := x.Obj.Decl.(*ast.FuncDecl)
			c.Blocked = !function
		} else if types.Universe.Lookup(x.Name) != nil {
			c.Builtin = true
		}
	case *ast.SelectorExpr:
		c.NameSpan = b.at(x.Sel)
		c.Name = x.Sel.Name
		if recv, ok := x.X.(*ast.Ident); ok {
			c.Receiver = recv.Name
			c.Blocked = recv.Obj != nil
		} else {
			c.Blocked = true
		}
	default:
		// +spec=Keep a display name for dereferenced and indexed callees.
		// Their full operand remains the binding site, never the inner identifier.
		// +case=component://internal/frontend/golang/extractor_test.go
		if id := operandName(fun); id != nil {
			c.Name = id.Name
		}
		c.CalleeExpression = b.at(n.Fun)
		c.Blocked = true
	}
	return c
}
