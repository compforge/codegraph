package golang

import (
	"go/ast"
	"go/token"
	"go/types"

	"github.com/compforge/codegraph/internal/ir"
)

type literalKey struct {
	field  bool
	target Ref
}

// The application is keyed by the entire expression. In handlers[i]()
// the signature belongs to the element, never to handlers or i.
type application struct {
	fun       types.TypeAndValue
	signature *types.Signature
	arguments []types.Type // named literal arguments only, in parameter order
	indexed   bool
}

// An index can have a callable result, but the container and index
// operands are never that element's runtime identity.
func (a application) blocksTarget() bool {
	return a.indexed || validType(a.fun.Type) && a.signature == nil && !a.fun.IsBuiltin()
}

// +spec=Only the file's own package view may publish its bindings. Test
// files can use production declarations without replacing their objects.
// +link=component://docs/compiler.md#go-成员选择
func (c *checker) indexFile(pkg *types.Package, info *types.Info, file *ast.File) {
	path := c.site(file.Name).Path
	b := goBindings{fset: c.fset}
	at := func(n ast.Node) ir.SourceLocation { return ir.SourceLocation{Path: path, Span: b.at(n)} }
	imports := map[types.Object]Ref{}
	for i, spec := range file.Imports {
		obj := info.Implicits[spec]
		if spec.Name != nil {
			obj = info.Defs[spec.Name]
		}
		if obj != nil {
			imports[obj] = ir.ImportItemRef(path, i, -1)
		}
	}
	for n := range ast.Preorder(file) {
		if c.ctx.Err() != nil {
			return
		}
		switch n := n.(type) {
		case *ast.Ident:
			if obj := info.Defs[n]; obj != nil && !c.ambiguous[obj] {
				if ref := c.decls[n.Pos()]; ref.IsDeclaration() {
					c.defs[ref] = obj
				}
			}
			if imp, ok := imports[info.Uses[n]]; ok {
				if c.index.DirectImports == nil {
					c.index.DirectImports = map[ir.SourceLocation]Ref{}
				}
				c.index.DirectImports[at(n)] = imp
			}
		case *ast.FuncLit:
			c.literals[at(n)] = info.TypeOf(n)
		case *ast.SelectorExpr:
			if id, ok := n.X.(*ast.Ident); ok {
				if imp, ok := info.Uses[id].(*types.PkgName); ok {
					// A missing package is still eligible for snapshot recovery.
					if imp.Imported().Complete() && !ast.IsExported(n.Sel.Name) {
						c.rejected[at(n.Sel)] = true
					}
					continue
				}
			}
			// A usable receiver makes an ambiguous, inaccessible or illegal
			// selection conclusive. No selection alone proves nothing.
			if info.Selections[n] == nil {
				tv := info.Types[n.X]
				if validType(tv.Type) && !c.ambiguousType(tv.Type) {
					if p, ok := types.Unalias(tv.Type).(*types.Pointer); ok && !validType(p.Elem()) {
						continue
					}
					obj, _, _ := types.LookupFieldOrMethod(tv.Type, tv.Addressable(), pkg, n.Sel.Name)
					if obj == nil || tv.IsType() {
						c.rejected[at(n.Sel)] = true
					}
				}
			}
		case *ast.CompositeLit:
			t := info.TypeOf(n)
			if !validType(t) || c.ambiguousType(t) {
				continue
			}
			c.literals[at(n)] = t
			if ptr, ok := t.Underlying().(*types.Pointer); ok {
				t = ptr.Elem()
			}
			_, fields := t.Underlying().(*types.Struct)
			for _, elt := range n.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				id, ok := kv.Key.(*ast.Ident)
				if !ok {
					continue
				}
				key := literalKey{field: fields}
				// +spec=Only direct fields participate in keyed writes and
				// callback provenance, including on SDKs that accept promotion.
				if v, ok := info.Uses[id].(*types.Var); fields && ok && v.IsField() {
					if _, index, _ := types.LookupFieldOrMethod(t, false, pkg, id.Name); len(index) == 1 {
						key.target = c.decls[v.Origin().Pos()]
					}
				}
				c.keys[at(id)] = key
			}
		case *ast.CallExpr:
			c.applications[at(n)] = checkedApplication(info, n)
		}
	}
}

func checkedApplication(info *types.Info, n *ast.CallExpr) application {
	app := application{fun: info.Types[n.Fun]}
	if !validType(app.fun.Type) {
		return app
	}
	app.signature, _ = app.fun.Type.Underlying().(*types.Signature)
	if _, ok := ast.Unparen(n.Fun).(*ast.IndexExpr); ok && !app.fun.IsType() {
		_, instantiated := info.Instances[operandName(n.Fun)]
		app.indexed = !instantiated
	}
	if app.signature == nil || app.signature.Variadic() || app.signature.Params().Len() != len(n.Args) {
		return app
	}
	for i, arg := range n.Args {
		expr := ast.Unparen(arg)
		if ptr, ok := expr.(*ast.UnaryExpr); ok && ptr.Op == token.AND {
			expr = ast.Unparen(ptr.X)
		}
		if _, ok := expr.(*ast.CompositeLit); !ok {
			continue
		}
		if app.arguments == nil {
			app.arguments = make([]types.Type, len(n.Args))
		}
		app.arguments[i] = info.TypeOf(arg)
	}
	return app
}

// go/types can keep one object after a redeclaration. Invalidate only
// the competing identities so unrelated references still use the SDK.
func (c *checker) conflictingDeclarations(pkg *types.Package, info *types.Info, files []*ast.File) {
	type key struct {
		owner *types.TypeName
		name  string
	}
	seen := map[key]types.Object{}
	for _, file := range files {
		for _, d := range file.Decls {
			switch decl := d.(type) {
			case *ast.FuncDecl:
				fn, ok := info.Defs[decl.Name].(*types.Func)
				if !ok || fn.Signature().Recv() == nil {
					if decl.Recv == nil && decl.Name.Name != "init" {
						c.checkPackageName(pkg, decl.Name)
					}
					continue
				}
				recv := namedReceiver(fn.Signature().Recv().Type())
				if recv == nil {
					continue
				}
				k := key{recv.Obj(), fn.Name()}
				if prev := seen[k]; prev != nil {
					c.ambiguous[prev] = true
					c.ambiguous[fn] = true
				}
				seen[k] = fn
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						c.checkPackageName(pkg, s.Name)
					case *ast.ValueSpec:
						for _, name := range s.Names {
							c.checkPackageName(pkg, name)
						}
					}
				}
			}
		}
	}
}

func (c *checker) checkPackageName(pkg *types.Package, id *ast.Ident) {
	if obj := pkg.Scope().Lookup(id.Name); obj != nil && obj.Pos() != id.Pos() {
		c.ambiguous[obj] = true
	}
}

func (c *checker) ambiguousType(t types.Type) bool {
	named := namedReceiver(t)
	return named != nil && c.ambiguous[named.Obj()]
}

func validType(t types.Type) bool { return t != nil && t.Underlying() != types.Typ[types.Invalid] }
