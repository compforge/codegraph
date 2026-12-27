package golang

import (
	"go/ast"
	"go/token"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func goCompositeKeys(f *Facts, file *ast.File, fset *token.FileSet, describe func(ast.Expr) *GoType) map[*ast.Ident]*GoType {
	declarations := map[int][]int{}
	for i, d := range f.Declarations {
		declarations[d.Start] = append(declarations[d.Start], i)
	}
	keys := map[*ast.Ident]*GoType{}
	// A nested literal may omit its type when the container explicitly
	// supplies the element or key type. Preserve the original type syntax.
	elided := map[*ast.CompositeLit]*GoType{}
	inherit := func(expr ast.Expr, typ *GoType) {
		if lit, ok := expr.(*ast.CompositeLit); ok && lit.Type == nil && typ != nil {
			elided[lit] = typ
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.TypeSpec:
			if typ := describe(n.Name); typ.Target >= 0 {
				f.Declarations[typ.Target].Extension = describe(n.Type)
			}
		case *ast.ValueSpec:
			for j, name := range n.Names {
				if name.Obj == nil || name.Obj.Kind != ast.Var || file.Scope.Lookup(name.Name) != name.Obj {
					continue
				}
				for _, i := range declarations[fset.Position(name.Pos()).Offset] {
					if f.Declarations[i].Kind == "variable" {
						if shape := packageVariableType(n, j, describe); shape != nil {
							f.Declarations[i].Extension = shape
						}
					}
				}
			}
		case *ast.Field:
			for _, name := range n.Names {
				for _, i := range declarations[fset.Position(name.Pos()).Offset] {
					if f.Declarations[i].Kind == "field" {
						shape := describe(n.Type)
						// Siblings can share type syntax but own different nested fields.
						if shape.Kind == "struct" {
							shape.Target = i
						}
						f.Declarations[i].Extension = shape
					}
				}
			}
			if len(n.Names) == 0 {
				for _, i := range declarations[fset.Position(n.Pos()).Offset] {
					if f.Declarations[i].Kind == "field" {
						f.Declarations[i].Extension = describe(n.Type)
					}
				}
			}
		case *ast.CompositeLit:
			hint := elided[n]
			if hint == nil {
				hint = describe(n.Type)
			}
			for _, element := range n.Elts {
				if pair, ok := element.(*ast.KeyValueExpr); ok {
					inherit(pair.Key, hint.Key)
					element = pair.Value
					if key, ok := pair.Key.(*ast.Ident); ok {
						keys[key] = hint
					}
				}
				inherit(element, hint.Element)
			}
		}
		return true
	})
	// Known index keys have ordinary expression semantics, including predeclared
	// values such as nil/true. Leave them on the existing lexical extraction path.
	for key, hint := range keys {
		if goIndexKey(f, hint, map[int]bool{}) {
			delete(keys, key)
		}
	}
	return keys
}

func goIndexKey(f *Facts, hint *GoType, seen map[int]bool) bool {
	if hint == nil {
		return false
	}
	if hint.Kind == "map" || hint.Kind == "array" {
		return true
	}
	if !hint.Bound || hint.Target < 0 || seen[hint.Target] {
		return false
	}
	seen[hint.Target] = true
	return goIndexKey(f, typeShape(f.Declarations[hint.Target].Extension), seen)
}

// A single syntax descriptor preserves lexical type identity for keys and receivers.
func goTypeDescriber(f *Facts, fset *token.FileSet, parameters map[*ast.Object]*ir.TypeParameter) func(ast.Expr) *GoType {
	declarations := map[int]int{}
	for i, d := range f.Declarations {
		declarations[d.Start] = i
	}
	var describe func(ast.Expr) *GoType
	describe = func(expr ast.Expr) *GoType {
		hint := &GoType{Target: -1}
	unwrap:
		for {
			switch n := expr.(type) {
			case *ast.ParenExpr:
				expr = n.X
			case *ast.StarExpr:
				hint.Pointer = true
				expr = n.X
			case *ast.IndexExpr, *ast.IndexListExpr:
				base, args := goTypeApplication(expr)
				if len(args) == 0 {
					break unwrap
				}
				for _, arg := range args {
					hint.Arguments = append(hint.Arguments, describe(arg))
				}
				expr = base
			default:
				break unwrap
			}
		}
		switch n := expr.(type) {
		case *ast.FuncType:
			hint.Kind = "function"
			if n.Params != nil {
				for _, field := range n.Params.List {
					var parameter *GoType
					switch field.Type.(type) {
					case *ast.Ident, *ast.SelectorExpr:
						parameter = describe(field.Type)
					}
					for i := 0; i < max(1, len(field.Names)); i++ {
						hint.Parameters = append(hint.Parameters, parameter)
					}
				}
			}
			if n.Results != nil {
				for _, field := range n.Results.List {
					for i := 0; i < max(1, len(field.Names)); i++ {
						hint.Results = append(hint.Results, describe(field.Type))
					}
				}
			}
		case *ast.Ellipsis:
			// Within the function a variadic parameter has slice type.
			hint.Kind, hint.Slice, hint.Element = "array", true, describe(n.Elt)
		case *ast.StructType:
			hint.Kind = "struct"
			if n.Fields != nil {
				hint.Fields = make(map[string]*GoType)
				for _, field := range n.Fields.List {
					if len(field.Names) == 0 {
						hint.Embedded = append(hint.Embedded, describe(field.Type))
						continue
					}
					shape := describe(field.Type)
					for _, id := range field.Names {
						if id.Name != "_" {
							hint.Fields[id.Name] = shape
						}
					}
				}
			}
		case *ast.MapType:
			hint.Kind = "map"
			hint.Key, hint.Element = describe(n.Key), describe(n.Value)
		case *ast.ArrayType:
			hint.Kind = "array"
			hint.Slice = n.Len == nil
			hint.Element = describe(n.Elt)
		case *ast.ChanType:
			if n.Dir == ast.SEND {
				hint.Kind = "send_channel"
			} else {
				hint.Kind = "channel"
				hint.Element = describe(n.Value)
			}
		case *ast.Ident:
			start := fset.PositionFor(n.Pos(), false).Offset
			hint.Site = Span{Start: start, End: start + len(n.Name)}
			hint.Name = n.Name
			if n.Obj != nil {
				hint.Bound = true
				hint.Parameter = parameters[n.Obj]
				if fn, ok := n.Obj.Decl.(*ast.FuncDecl); ok {
					hint.Kind = "function_ref"
					if i, found := declarations[fset.Position(fn.Pos()).Offset]; found {
						hint.Target = i
					}
				}
				if decl, ok := n.Obj.Decl.(*ast.TypeSpec); ok {
					if i, found := declarations[fset.Position(decl.Pos()).Offset]; found {
						hint.Target = i
					}
				}
			}
		case *ast.SelectorExpr:
			if qualifier, ok := n.X.(*ast.Ident); ok && qualifier.Obj == nil {
				hint.Name, hint.Module = n.Sel.Name, qualifier.Name
			}
		}
		return hint
	}
	return describe
}

// A selector in another file has no AST object for this variable. Preserve
// its type syntax in the declaring file, including that file's import aliases.
func packageVariableType(spec *ast.ValueSpec, slot int, describe func(ast.Expr) *GoType) *GoType {
	if spec.Type != nil {
		return describe(spec.Type)
	}
	if slot >= len(spec.Values) {
		return nil
	}
	expr := ast.Unparen(spec.Values[slot])
	addr, ok := expr.(*ast.UnaryExpr)
	pointer := ok && addr.Op == token.AND
	if pointer {
		expr = ast.Unparen(addr.X)
	}
	lit, ok := expr.(*ast.CompositeLit)
	if !ok {
		return nil
	}
	shape := describe(lit.Type)
	shape.Pointer = pointer
	return shape
}

// Only a complete keyed initializer can prove that an absent field
// has its zero value. The declaring type is checked after name binding.
func (b goBindings) keyedLiteral(e *ast.CompositeLit, shape *GoType) (ir.ObjectLiteral, bool) {
	if shape.Name == "" {
		return ir.ObjectLiteral{}, false
	}
	lit := ir.ObjectLiteral{Shape: shape, Fields: make(map[string]ir.ObjectField, len(e.Elts))}
	for _, elem := range e.Elts {
		pair, ok := elem.(*ast.KeyValueExpr)
		if !ok {
			return ir.ObjectLiteral{}, false
		}
		key, ok := pair.Key.(*ast.Ident)
		if !ok {
			return ir.ObjectLiteral{}, false
		}
		if _, duplicate := lit.Fields[key.Name]; duplicate {
			return ir.ObjectLiteral{}, false
		}
		lit.Fields[key.Name] = ir.ObjectField{Span: b.at(pair), Key: b.at(key), Value: b.at(pair.Value)}
	}
	return lit, true
}
