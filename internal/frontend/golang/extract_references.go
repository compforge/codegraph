package golang

import (
	"go/ast"
	"go/token"
	"go/types"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func extractGoReferences(f *Facts, file *ast.File, fset *token.FileSet, assignments goBindings, describe func(ast.Expr) *GoType) map[*ast.Ident][]*GoType {
	keys := goCompositeKeys(f, file, fset, describe)
	roles := goUseRoles(file)
	excluded := map[*ast.Ident]bool{file.Name: true}
	receivers := map[*ast.Ident]string{}
	members := map[*ast.Ident][]*GoType{}
	selectors := map[*ast.Ident]bool{}
	aliasTargets := map[*ast.Ident]bool{}
	var ids []*ast.Ident
	reference := func(id *ast.Ident) Reference {
		span := assignments.at(id)
		return Reference{Kind: roles[id], AliasTarget: aliasTargets[id], Name: id.Name, Receiver: receivers[id], Extension: usageHints{Key: keys[id]}, Span: span, Owner: syntax.ReferenceOwner(f, span)}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			if excluded[n] || n.Name == "_" || n.Obj != nil && n.Obj.Pos() == n.Pos() {
				return true
			}
			if n.Obj == nil && keys[n] == nil && !selectors[n] && types.Universe.Lookup(n.Name) != nil {
				names := predeclaredNames(f)
				names.Uses = append(names.Uses, reference(n))
			} else {
				ids = append(ids, n)
			}
		case *ast.TypeSpec:
			if n.Assign.IsValid() {
				switch rhs := ast.Unparen(n.Type).(type) {
				case *ast.Ident:
					aliasTargets[rhs] = true
				case *ast.SelectorExpr:
					aliasTargets[rhs.Sel] = true
				}
			}
		case *ast.ImportSpec:
			if n.Name != nil {
				excluded[n.Name] = true
			}
		case *ast.FuncDecl:
			excluded[n.Name] = true
			if n.Recv != nil {
				ast.Inspect(n.Recv, func(node ast.Node) bool {
					switch x := node.(type) {
					case *ast.IndexExpr:
						if id, ok := x.Index.(*ast.Ident); ok {
							excluded[id] = true
						}
					case *ast.IndexListExpr:
						for _, index := range x.Indices {
							if id, ok := index.(*ast.Ident); ok {
								excluded[id] = true
							}
						}
					}
					return true
				})
			}
		case *ast.Field:
			for _, name := range n.Names {
				excluded[name] = true
			}
		case *ast.SelectorExpr:
			selectors[n.Sel] = true
			if recv, ok := n.X.(*ast.Ident); ok {
				receivers[n.Sel] = recv.Name
				if recv.Obj == nil {
					// The checker identifies package names at the qualifier token.
					if f.MemberReceivers == nil {
						f.MemberReceivers = make(map[Span]Span)
					}
					f.MemberReceivers[assignments.at(n.Sel)] = assignments.at(recv)
					return true
				}
			}
			members[n.Sel] = goMemberReceiverTypes(n.X, assignments, describe)
		}
		return true
	})
	f.References = make([]Reference, len(ids))
	for idx, id := range ids {
		ref := reference(id)
		if keys[id] != nil {
			ref.Kind = ir.CompositeKeyUse
		}
		if hints, member := members[id]; member {
			ref.Member = true
			ref.Extension = usageHints{Key: keys[id], Receivers: hints}
		}
		if id.Obj != nil && !ref.Member {
			target := -1
			start := -1
			switch decl := id.Obj.Decl.(type) {
			case *ast.FuncDecl:
				start = fset.Position(decl.Pos()).Offset
			case *ast.TypeSpec:
				start = fset.Position(decl.Pos()).Offset
			case *ast.ValueSpec:
				// A ValueSpec shares syntax across names, but each name has its own
				// declaration node. Follow the AST binding to preserve shadowing.
				for _, name := range decl.Names {
					if name.Obj == id.Obj {
						start = fset.Position(name.Pos()).Offset
						break
					}
				}
			}

			for i, d := range f.Declarations {
				if d.Name == id.Name && d.Start == start {
					target = i
					break
				}
			}
			f.RecordLocal(ref.Span, target)
		}
		f.References[idx] = ref
	}
	return members
}

// goUseRoles labels only the operated-on expression. In a[i] = v, a and i
// remain reads; in obj.field = v only field is written.
func goUseRoles(file *ast.File) map[*ast.Ident]pkg.RelationKind {
	roles := map[*ast.Ident]pkg.RelationKind{}
	var mark func(ast.Expr, pkg.RelationKind)
	mark = func(e ast.Expr, kind pkg.RelationKind) {
		switch e := e.(type) {
		case *ast.Ident:
			roles[e] = kind
		case *ast.SelectorExpr:
			roles[e.Sel] = kind
		case *ast.ParenExpr:
			mark(e.X, kind)
		}
	}

	var markType func(ast.Expr)
	markType = func(e ast.Expr) {
		switch e := e.(type) {
		case *ast.Ident:
			roles[e] = pkg.UsesType
		case *ast.SelectorExpr:
			roles[e.Sel] = pkg.UsesType
		case *ast.ParenExpr:
			markType(e.X)
		case *ast.StarExpr:
			markType(e.X)
		case *ast.ArrayType:
			markType(e.Elt) // Array lengths are value reads.
		case *ast.MapType:
			markType(e.Key)
			markType(e.Value)
		case *ast.ChanType:
			markType(e.Value)
		case *ast.Ellipsis:
			markType(e.Elt)
		case *ast.IndexExpr:
			markType(e.X)
			markType(e.Index)
		case *ast.IndexListExpr:
			markType(e.X)
			for _, arg := range e.Indices {
				markType(arg)
			}
		case *ast.UnaryExpr:
			markType(e.X)
		case *ast.BinaryExpr:
			markType(e.X)
			markType(e.Y)
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Field:
			markType(n.Type)
		case *ast.TypeSpec:
			markType(n.Type)
		case *ast.ValueSpec:
			markType(n.Type)
		case *ast.CompositeLit:
			markType(n.Type)
		case *ast.TypeAssertExpr:
			markType(n.Type)
		case *ast.TypeSwitchStmt:
			for _, stmt := range n.Body.List {
				for _, typ := range stmt.(*ast.CaseClause).List {
					markType(typ)
				}
			}
		case *ast.CallExpr:
			fun, args := goTypeApplication(n.Fun)
			mark(fun, ir.CallTargetUse)
			for _, arg := range args {
				markType(arg)
			}
			if id, ok := n.Fun.(*ast.Ident); ok && id.Obj == nil && (id.Name == "make" || id.Name == "new") && len(n.Args) > 0 {
				markType(n.Args[0])
			}
		case *ast.AssignStmt:
			kind := pkg.Writes
			if n.Tok != token.ASSIGN && n.Tok != token.DEFINE {
				kind = ir.ReadWriteUse
			}
			for _, lhs := range n.Lhs {
				mark(lhs, kind)
			}
		case *ast.IncDecStmt:
			mark(n.X, ir.ReadWriteUse)
		case *ast.RangeStmt:
			if n.Tok == token.ASSIGN {
				mark(n.Key, pkg.Writes)
				mark(n.Value, pkg.Writes)
			}
		}
		return true
	})
	return roles
}
