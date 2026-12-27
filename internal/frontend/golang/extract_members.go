package golang

import (
	"go/ast"
	"go/token"
)

func goMemberReceiverTypes(expr ast.Expr, assignments goBindings, describe func(ast.Expr) *GoType) []*GoType {
	seen := map[*ast.Object]bool{}
	var value func(ast.Expr) []*GoType
	var result func(*ast.CallExpr, int) []*GoType
	project := func(kind, name string, inputs []*GoType) []*GoType {
		if len(inputs) == 0 {
			return nil
		}
		return []*GoType{{Kind: kind, Name: name, Inputs: inputs, Target: -1}}
	}
	value = func(expr ast.Expr) []*GoType {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			return value(e.X)
		case *ast.StarExpr:
			if id, ok := e.X.(*ast.Ident); ok && id.Obj == nil {
				// A method expression can name a type declared in another file.
				return []*GoType{describe(e)}
			}
			types := value(e.X)
			for _, t := range types {
				t.Addressable = true
			}
			return types
		case *ast.UnaryExpr:
			if e.Op == token.ARROW {
				return project("receive", "", value(e.X))
			}
			types := value(e.X)
			if e.Op == token.AND {
				for _, t := range types {
					t.Pointer = true
				}
			}
			return types
		case *ast.Ident:
			if e.Obj == nil || seen[e.Obj] {
				return nil
			}
			seen[e.Obj] = true
			defer delete(seen, e.Obj)
			var out []*GoType
			for _, typ := range goObjectTypeExpressions(e, assignments, map[*ast.Object]bool{}) {
				switch {
				case typ.IsType:
					out = append(out, describe(typ.Expr))
				case typ.Projection != "":
					out = append(out, project(typ.Projection, "", value(typ.Expr))...)
				default:
					if call, ok := typ.Expr.(*ast.CallExpr); ok {
						out = append(out, result(call, typ.Result)...)
					} else {
						out = append(out, value(typ.Expr)...)
					}
				}
			}
			if e.Obj.Kind == ast.Var {
				for _, t := range out {
					t.Addressable = true
				}
			}
			return out
		case *ast.CompositeLit:
			return []*GoType{describe(e.Type)}
		case *ast.TypeAssertExpr:
			return []*GoType{describe(e.Type)}
		case *ast.SelectorExpr:
			if qualifier, ok := e.X.(*ast.Ident); ok && qualifier.Obj == nil {
				return []*GoType{describe(e)}
			}
			return project("member", e.Sel.Name, value(e.X))
		case *ast.IndexExpr:
			// Qualified/cross-file type applications bind by loaded type identity.
			// A value with that name cannot coexist in the same package scope.
			if selected, ok := e.X.(*ast.SelectorExpr); ok {
				if qualifier, ok := selected.X.(*ast.Ident); ok && qualifier.Obj == nil {
					return []*GoType{describe(e)}
				}
			}
			if id, ok := e.X.(*ast.Ident); ok && (id.Obj == nil || id.Obj.Kind == ast.Typ) {
				return []*GoType{describe(e)}
			}
			return project("element", "", value(e.X))
		case *ast.IndexListExpr:
			return []*GoType{describe(e)}
		case *ast.SliceExpr:
			return value(e.X)
		case *ast.FuncLit:
			return []*GoType{describe(e.Type)}
		case *ast.CallExpr:
			return result(e, 0)
		}
		return nil
	}
	result = func(call *ast.CallExpr, slot int) []*GoType {
		var declared *GoType
		var site, use Span
		callee, args := goTypeApplication(ast.Unparen(call.Fun))
		if id, ok := callee.(*ast.Ident); ok {
			use = assignments.at(id)
			if id.Obj == nil && slot == 0 && len(call.Args) > 0 {
				switch id.Name {
				case "new", "make":
					t := describe(call.Args[0])
					if id.Name == "new" {
						t.Pointer = true
					}
					return []*GoType{t}
				case "append":
					return value(call.Args[0])
				}
			}
			if id.Obj != nil && id.Obj.Kind == ast.Typ {
				if slot == 0 {
					return []*GoType{describe(call.Fun)}
				}
				return nil
			}
			// +spec=Keep the written type and the original callable site.
			// Either declaration may be missing from a partial snapshot.
			// +link=component://docs/frontend/go.md#go-成员选择
			switch src := assignments.stableSource(id).(type) {
			case *ast.Ident:
				// Instances are keyed by the original identifier, while
				// callable bindings belong to the use of the local copy.
				if src != id {
					site = assignments.at(src)
				}
			case *ast.SelectorExpr:
				origins := goObjectTypeExpressions(id, assignments, map[*ast.Object]bool{})
				if len(origins) == 1 && origins[0].IsType {
					declared = describe(origins[0].Expr)
				}
				callee = src
			}
		}
		var inputs []*GoType
		switch fn := callee.(type) {
		case *ast.Ident:
			// The operand site links both direct calls and aliases to their
			// callable binding. Typed variables can also supply a signature
			// without a known function declaration.
			inputs = []*GoType{{Kind: "function_ref", Site: assignments.at(fn), Name: fn.Name, Target: -1}}
			if fn.Obj != nil && fn.Obj.Kind != ast.Fun {
				inputs = append(inputs, value(fn)...)
			}
		case *ast.SelectorExpr:
			qualifier, _ := ast.Unparen(fn.X).(*ast.Ident)
			if qualifier != nil && seen[qualifier.Obj] {
				// A self-update such as v = v.Next() supplies no new root.
				return nil
			}
			site = assignments.at(fn.Sel)
			operand := &GoType{Kind: "function_ref", Site: site, Declared: declared, Name: fn.Sel.Name, Target: -1}
			if qualifier != nil && qualifier.Obj == nil {
				// +spec=Only the unshadowed standard library slices.Clone returns S for Clone[S ~[]E, E any](s S).
				// +link=component://docs/frontend/go.md#语言能力与限制
				if fn.Sel.Name == "Clone" && slot == 0 && len(call.Args) == 1 && assignments.importsSlices(qualifier.Name) {
					if len(args) > 0 {
						return []*GoType{describe(args[0])}
					}
					types := value(call.Args[0])
					for _, typ := range types {
						typ.Addressable = false
					}
					return types
				}
				operand.Module = qualifier.Name
			} else {
				operand.Inputs = value(fn.X)
			}
			inputs = []*GoType{operand}
		default:
			inputs = value(callee)
		}
		if len(inputs) == 0 {
			return nil
		}
		return []*GoType{{Kind: "result", Application: assignments.at(call), Site: site, Callee: use, Inputs: inputs, Result: slot, Target: -1}}
	}
	return value(expr)
}

func (b goBindings) importsSlices(name string) bool {
	for _, imp := range b.imports {
		if imp.Path == "slices" && (imp.Alias == name || imp.Alias == "" && name == "slices") {
			return true
		}
	}
	return false
}
