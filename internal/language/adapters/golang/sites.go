package golang

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// Both states exclude guesses by method name. An incomplete promotion
// path still permits lookup through a known declaration in the snapshot.
type selectionGap uint8

const (
	partialSelection selectionGap = iota + 1
	illegalSelection
)

type literalKey struct {
	field  bool
	target Ref
}

// The application is keyed by the entire expression. In handlers[i]()
// the signature belongs to the element, never to handlers or i.
type application struct {
	fun              types.TypeAndValue
	signature        *types.Signature
	result           types.Type
	arguments        []types.Type // named literal arguments only, in parameter order
	indexed          bool
	invalidArguments bool
}

// +spec=For a type parameter, go/types checks the common signature of
// the type set. It records the call (even a void call), while the operand
// still has the constraint interface as its underlying type.
// +link=component://docs/languages.md#go
func (a application) blocksTarget() bool {
	// Indexed elements have results but never identify their container
	// or index as the runtime target.
	if a.indexed || a.fun.IsType() {
		return true
	}
	if !validType(a.fun.Type) || a.fun.IsBuiltin() || a.signature != nil {
		return false
	}
	_, parameter := types.Unalias(a.fun.Type).(*types.TypeParam)
	return !parameter || a.result == nil
}

// A missing application permits signature recovery. A recorded void
// call has an empty tuple, so no slot can be synthesized for it.
func (a application) resultAt(slot int) (types.Type, bool) {
	if tuple, ok := a.result.(*types.Tuple); ok {
		if slot >= tuple.Len() {
			return nil, false
		}
		return tuple.At(slot).Type(), true
	}
	return a.result, a.result == nil || slot == 0
}

func signatureOf(t types.Type) *types.Signature {
	if !validType(t) {
		return nil
	}
	sig, _ := t.Underlying().(*types.Signature)
	return sig
}

// +spec=Only the file's own package view may publish its bindings. Test
// files can use production declarations without replacing their objects.
// +link=component://docs/compiler.md#go-成员选择
func (c *checker) indexFile(pkg *types.Package, info *types.Info, file *ast.File, partial bool) {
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
						c.selectionGaps[at(n.Sel)] = illegalSelection
					}
					continue
				}
			}
			// A usable receiver makes an ambiguous, inaccessible or illegal
			// selection conclusive. No selection alone proves nothing.
			if info.Selections[n] == nil {
				tv := info.Types[n.X]
				if validType(tv.Type) && !c.ambiguousType(tv.Type) {
					obj, index, indirect := types.LookupFieldOrMethod(tv.Type, tv.Addressable(), pkg, n.Sel.Name)
					if obj == nil && index == nil && !indirect && c.missingEmbedding(tv.Type, map[types.Type]bool{}) {
						c.selectionGaps[at(n.Sel)] = partialSelection
						continue
					}
					if obj == nil || tv.IsType() {
						c.selectionGaps[at(n.Sel)] = illegalSelection
					}
				}
			}
		case *ast.CompositeLit:
			t := info.TypeOf(n)
			if !validType(t) || c.ambiguousType(t) {
				continue
			}
			if ptr, ok := t.Underlying().(*types.Pointer); ok {
				t = ptr.Elem()
				if !validType(t) || c.ambiguousType(t) {
					continue
				}
			}
			c.literals[at(n)] = t
			fields, indexed := false, false
			switch t.Underlying().(type) {
			case *types.Struct:
				fields = true
			case *types.Map, *types.Slice, *types.Array:
				indexed = true
			}
			for _, elt := range n.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				id, ok := kv.Key.(*ast.Ident)
				if !ok {
					continue
				}
				if !fields && !indexed && info.Uses[id] == nil {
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
			c.applications[at(n)] = c.checkedApplication(info, n, partial)
		}
	}
}

// Only missing embeddings can hide a promoted member. An unrelated
// missing field type cannot invalidate a negative lookup.
func (c *checker) missingEmbedding(t types.Type, seen map[types.Type]bool) bool {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	if !validType(t) || c.ambiguousType(t) {
		return true
	}
	if tp, ok := types.Unalias(t).(*types.TypeParam); ok && !validType(tp.Constraint()) {
		return true
	}
	if seen[t] || c.ctx.Err() != nil {
		return false
	}
	seen[t] = true
	switch x := t.Underlying().(type) {
	case *types.Struct:
		for field := range x.Fields() {
			if field.Embedded() && c.missingEmbedding(field.Type(), seen) {
				return true
			}
		}
	case *types.Interface:
		for base := range x.EmbeddedTypes() {
			if c.missingEmbedding(base, seen) {
				return true
			}
		}
	}
	return false
}

func (c *checker) checkedApplication(info *types.Info, n *ast.CallExpr, partial bool) application {
	app := application{fun: info.Types[n.Fun], result: info.TypeOf(n)}
	app.signature = signatureOf(app.fun.Type)
	if index, ok := ast.Unparen(n.Fun).(*ast.IndexExpr); ok && !app.fun.IsType() {
		_, instantiated := info.Instances[operandName(index.X)]
		base := info.Types[index.X]
		app.indexed = !instantiated && (validType(app.fun.Type) || base.IsValue() && signatureOf(base.Type) == nil)
	}
	if app.blocksTarget() || app.signature == nil || app.signature.Variadic() || n.Ellipsis.IsValid() {
		return app
	}
	app.invalidArguments = partial && c.invalidArguments(info, n, app.signature)
	if app.invalidArguments || app.signature.Params().Len() != len(n.Args) {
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

// +spec=Only definitive mismatches exclude an invocation from argument
// flow. A single nested call can supply several slots. If the SDK cannot
// align those operands, keep the unknown input in the callback join.
// +link=component://docs/languages.md#go
func (c *checker) invalidArguments(info *types.Info, call *ast.CallExpr, sig *types.Signature) bool {
	id := operandName(call.Fun)
	fn, ok := info.Uses[id].(*types.Func)
	if !ok || fn.Signature().Recv() != nil {
		return false
	}
	if len(call.Args) == 1 {
		if nested, ok := ast.Unparen(call.Args[0]).(*ast.CallExpr); ok {
			t := info.TypeOf(nested)
			if _, tuple := t.(*types.Tuple); tuple || !validType(t) {
				return false
			}
		}
	}
	if len(call.Args) != sig.Params().Len() {
		return true
	}
	// go/types can retain an instance before checking its constraints.
	if instance, ok := info.Instances[id]; ok {
		if _, err := types.Instantiate(nil, fn.Signature(), slices.Collect(instance.TypeArgs.Types()), true); err != nil {
			return true
		}
	}
	for i, arg := range call.Args {
		actual := info.TypeOf(arg)
		if c.incomplete(actual) {
			continue
		}
		formal := sig.Params().At(i).Type()
		if param, ok := types.Unalias(formal).(*types.TypeParam); ok {
			// Inference may leave a generic signature. Check independent
			// constraints only, without guessing missing type arguments.
			iface := param.Underlying().(*types.Interface)
			if !c.incomplete(iface) && !types.Satisfies(types.Default(actual), iface) {
				return true
			}
		} else if !c.incomplete(formal) && !types.AssignableTo(actual, formal) {
			return true
		}
	}
	return false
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
