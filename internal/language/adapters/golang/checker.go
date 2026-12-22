package golang

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

// Only detached source identities leave this build. The extraction cache
// never owns the FileSet or a package checked against another snapshot.
type selectorChecker struct {
	ctx       context.Context
	index     *ir.Index
	fset      *token.FileSet
	files     map[string]*ast.File
	decls     map[token.Pos]Ref
	packages  map[packageView]*types.Package
	selected  map[ir.SourceLocation]*types.Selection
	callables map[ir.SourceLocation]checkedCallable
	results   map[types.Type]*GoType
	params    map[ir.SourceLocation]ir.TypeParameter
	pending   map[ir.SourceLocation]Ref // imported type operands awaiting publication
}

type checkedCallable struct {
	signature *types.Signature
	function  *types.Func
	arguments *types.TypeList
}

type packageView struct {
	root  Ref
	tests bool
}

func newSelectorChecker(ctx context.Context, index *ir.Index) *selectorChecker {
	return &selectorChecker{
		ctx:       ctx,
		index:     index,
		fset:      token.NewFileSet(),
		files:     map[string]*ast.File{},
		decls:     map[token.Pos]Ref{},
		packages:  map[packageView]*types.Package{},
		selected:  map[ir.SourceLocation]*types.Selection{},
		callables: map[ir.SourceLocation]checkedCallable{},
		results:   map[types.Type]*GoType{},
		params:    map[ir.SourceLocation]ir.TypeParameter{},
		pending:   map[ir.SourceLocation]Ref{},
	}
}

// +spec=Charge the query before checking the package and each accepted
// declaration before publication, including when the package is cached.
// +link=component://docs/compiler.md#go-成员选择
func (c *selectorChecker) project(g *ir.Graph, at ir.SourceLocation, limit int) (bool, error) {
	if err := g.Values.Charge(1); err != nil {
		return false, err
	}
	c.check(packageView{root: c.index.Roots[at.Path], tests: strings.HasSuffix(at.Path, "_test.go")})
	if err := c.ctx.Err(); err != nil {
		return false, err
	}
	// Type names in an invalid expression can still have a unique SDK
	// binding. Keep it for inference and the later member selection pass.
	for site, ref := range c.pending {
		b := ir.NameBinding{Targets: []ir.BindingTarget{{Ref: ref, Confidence: ir.Constrained}}}
		if err := g.BindName(site, b, limit); err != nil {
			return false, err
		}
	}
	clear(c.pending)
	selection := c.selected[at]
	if selection == nil {
		return false, nil
	}
	var members []ir.MethodTarget
	err := c.visitOrigins(selection, func(obj types.Object, inherited bool) error {
		ref := c.decls[obj.Pos()]
		if !ref.IsDeclaration() {
			return nil
		}
		d := c.index.Files[ref.Path].Declarations[ref.Declaration]
		if d.Name != obj.Name() || d.Kind != "method" && d.Kind != "field" {
			return nil
		}
		// An anonymous embedding may have a method but no graph declaration.
		// Only mapped candidates consume the remaining evidence budget.
		if len(members) >= limit {
			return ErrEdgeLimit
		}
		members = append(members, ir.MethodTarget{BindingTarget: bindingTarget{Ref: ref, Confidence: ir.Constrained}, Inherited: inherited})
		return nil
	})
	if err != nil {
		return false, err
	}
	if len(members) == 0 {
		return false, nil
	}
	if err := g.Values.Charge(len(members)); err != nil {
		return false, err
	}
	g.Selections[at] = ir.Selection{Known: true, Members: members, Receiver: c.typeIdentity(selection.Recv())}
	return true, nil
}

// The receiver of a promoted member and the member's declaring type
// may be different. Retain the SDK expression's own named type in IR.
func namedReceiver(t types.Type) *types.Named {
	t = types.Unalias(t)
	if ptr, ok := t.(*types.Pointer); ok {
		t = types.Unalias(ptr.Elem())
	}
	named, _ := t.(*types.Named)
	return named
}

func (c *selectorChecker) typeIdentity(t types.Type) ir.Type {
	if named := namedReceiver(t); named != nil {
		ref := c.decls[named.Obj().Pos()]
		if ref.IsDeclaration() && c.index.Entities[ref].IsType() {
			return ir.Type{Symbol: c.index.SymbolOf(ref).ID, Confidence: ir.Constrained}
		}
	}
	return ir.Type{}
}

// +spec=The SDK supplies the signature at the call or its stable source.
// A function type establishes result slots, never a runtime target.
// +link=component://docs/compiler.md#go-成员选择
func (c *selectorChecker) resultType(at ir.SourceLocation, slot int) *GoType {
	sig := c.callables[at].signature
	if sel := c.selected[at]; sel != nil {
		sig, _ = sel.Type().Underlying().(*types.Signature)
	}
	if sig == nil || slot >= sig.Results().Len() {
		return nil
	}
	return c.resultShape(sig.Results().At(slot).Type())
}

// +spec=An invalid result does not invalidate the SDK's choice of callable
// or its type arguments. Bind only that declaration at the usage site.
// +link=component://docs/compiler.md#go-成员选择
func (c *selectorChecker) appliedResult(at ir.SourceLocation, slot int, methods *methodIndex) (ir.Type, error) {
	instance := c.callables[at]
	fn, args := instance.function, instance.arguments
	var target, owner Ref
	if sel := c.selected[at]; sel != nil {
		target = c.decls[sel.Obj().Pos()]
		owner = target
		var named *types.Named
		fn, _ = sel.Obj().(*types.Func)
		if fn != nil {
			named = namedReceiver(fn.Signature().Recv().Type())
		} else {
			named = namedReceiver(selectionReceiver(sel))
		}
		if named == nil {
			return ir.Type{}, nil
		}
		// An interface method uses the declaring interface's parameters.
		// A concrete method declares its own receiver parameters.
		if sel.Kind() == types.FieldVal || types.IsInterface(named) {
			owner = c.decls[named.Obj().Pos()]
		}
		args = named.TypeArgs()
	} else if fn != nil {
		target = c.decls[fn.Pos()]
		owner = target
	}
	if !target.IsDeclaration() || !owner.IsDeclaration() {
		return ir.Type{}, nil
	}
	decl := c.index.Files[target.Path].Declarations[target.Declaration]
	sig := typeShape(decl.Extension)
	if sig == nil || sig.Kind != "function" || slot >= len(sig.Results) || sig.Results[slot] == nil {
		return ir.Type{}, nil
	}
	throughDefinition := fn == nil && (target.Path != owner.Path || decl.Parent != owner.Declaration)
	if args.Len() == 0 && !throughDefinition {
		return methods.projectedValue(target.Path, sig.Results[slot], false, nil)
	}
	if err := methods.graph.Values.Charge(args.Len()); err != nil {
		return ir.Type{}, err
	}
	param := c.index.Files[owner.Path].Declarations[owner.Declaration]
	frame := ir.Substitution{Owner: ir.SourceLocation{Path: owner.Path, Span: param.NameSpan}}
	frame.Operands = make([]ir.Type, args.Len())
	for i := range args.Len() {
		if arg := c.resultShape(args.At(i)); arg != nil {
			frame.Operands[i] = structuralType(at.Path, arg)
		}
	}
	bindings := ir.TypeMapper{frame}
	if throughDefinition {
		// +spec=Selection.Index stops at the receiver of the field. A
		// defined type may reorder arguments on the way to its declaration.
		// +link=component://docs/compiler.md#不完整的泛型结果
		use := c.index.Files[at.Path]
		lookup := goSelector{use: &use, name: decl.Name, files: c.index.Files, methods: methods, project: true}
		root := goSelection{Ref: owner, frame: &frame, fieldsOnly: true}
		matches, _, err := lookup.direct(c.ctx, root)
		if err != nil {
			return ir.Type{}, err
		}
		if len(matches) != 1 || matches[0].Ref != target || matches[0].frame == nil {
			return ir.Type{}, nil
		}
		bindings = matches[0].mapper()
	}
	return methods.projectedValue(target.Path, sig.Results[slot], false, bindings)
}

// Reuse shape identity across solver iterations. Follow type arguments,
// never the underlying type of a named result, which can be recursive.
func (c *selectorChecker) resultShape(t types.Type) *GoType {
	t = types.Unalias(t)
	if shape, ok := c.results[t]; ok {
		return shape
	}
	var shape *GoType
	switch typ := t.(type) {
	case *types.Slice:
		if elem := c.resultShape(typ.Elem()); elem != nil {
			shape = &GoType{Kind: "array", Target: -1, Slice: true, Element: elem, partial: elem.partial}
		}
	case *types.Array:
		if elem := c.resultShape(typ.Elem()); elem != nil {
			shape = &GoType{Kind: "array", Target: -1, Element: elem, partial: elem.partial}
		}
	case *types.Chan:
		if typ.Dir() == types.SendOnly {
			shape = &GoType{Kind: "send_channel", Target: -1}
			break
		}
		if elem := c.resultShape(typ.Elem()); elem != nil {
			shape = &GoType{Kind: "channel", Target: -1, Element: elem, partial: elem.partial}
		}
	case *types.Map:
		key, elem := c.resultShape(typ.Key()), c.resultShape(typ.Elem())
		if key != nil || elem != nil {
			shape = &GoType{Kind: "map", Target: -1, Key: key, Element: elem, partial: key == nil || elem == nil || key.partial || elem.partial}
		}
	case *types.Pointer:
		switch elem := types.Unalias(typ.Elem()).(type) {
		case *types.Struct, *types.Named:
			if base := c.resultShape(elem); base != nil {
				view := *base
				view.Pointer = true
				shape = &view
			}
		}
	case *types.Struct:
		// Anonymous type arguments have no declaration identity. Field
		// visibility still depends on their original package.
		shape = &GoType{Kind: "struct", Target: -1, Fields: make(map[string]*GoType)}
		if typ.NumFields() > 0 {
			shape.structFile = c.fset.PositionFor(typ.Field(0).Pos(), false).Filename
		}
		for field := range typ.Fields() {
			if !field.Embedded() && field.Name() != "_" {
				child := c.resultShape(field.Type())
				shape.Fields[field.Name()] = child
				shape.partial = shape.partial || child == nil || child.partial
			}
		}
	case *types.Interface:
		// An empty interface such as any has no members to recover.
		if typ.Empty() {
			shape = &GoType{Bound: true, Target: -1}
		}
	case *types.Basic:
		// A built-in map key or value needs no declaration. A missing
		// type recovered by the checker must still allow fallback.
		if typ.Kind() != types.Invalid {
			shape = &GoType{Bound: true, Target: -1}
		}
	case *types.Named:
		id := c.typeIdentity(typ).Symbol
		if id.Anchor.IsDeclaration() {
			shape = &GoType{Name: typ.Obj().Name(), Bound: true, Target: id.Anchor.Declaration, symbol: &id}
			// +spec=Keep each applied argument in its original slot, even
			// when another argument has no projectable source identity.
			// +link=component://docs/compiler.md#go-成员选择
			for arg := range typ.TypeArgs().Types() {
				child := c.resultShape(arg)
				shape.Arguments = append(shape.Arguments, child)
				shape.partial = shape.partial || child != nil && child.partial
			}
		}
	}
	c.results[t] = shape
	return shape
}

// +spec=An import must resolve to one admitted production package. Neither
// the host toolchain nor a test-only declaration supplies missing source.
// +link=component://docs/languages.md#go
type packageImports struct {
	checker *selectorChecker
	roots   map[string]Ref
}

func (i packageImports) Import(path string) (*types.Package, error) {
	if root, ok := i.roots[path]; ok {
		if pkg := i.checker.check(packageView{root: root}); pkg != nil {
			return pkg, nil
		}
	}
	return nil, fmt.Errorf("package %q unavailable in snapshot", path)
}

func (c *selectorChecker) parse(f Facts) *ast.File {
	if file := c.files[f.Path]; file != nil {
		return file
	}
	file, err := parser.ParseFile(c.fset, f.Path, f.Source, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	c.files[f.Path] = file
	src := c.fset.File(file.Pos())
	for i, d := range f.Declarations {
		if d.NameSpan.End > d.NameSpan.Start {
			pos := src.Pos(d.NameSpan.Start)
			// Grouped fields can share one nested type expression. A byte
			// position alone cannot distinguish the two enclosing fields.
			if _, exists := c.decls[pos]; exists {
				c.decls[pos] = Ref{}
			} else {
				c.decls[pos] = ir.DeclarationRef(f.Path, i)
			}
		}
	}
	return file
}

func (c *selectorChecker) check(view packageView) *types.Package {
	if pkg, seen := c.packages[view]; seen {
		return pkg
	}
	// Recursive imports see an unavailable package, never a half-built scope.
	c.packages[view] = nil
	var files []*ast.File
	type dotImport struct {
		path string
		root Ref
	}
	dotImports := map[dotImport]bool{}
	imports := packageImports{checker: c, roots: map[string]Ref{}}
	for _, entry := range c.index.Namespace(view.root).Contributions() {
		if c.ctx.Err() != nil {
			return nil
		}
		if !view.tests && strings.HasSuffix(entry.Path, "_test.go") {
			continue
		}
		f := c.index.Files[entry.Path]
		file := c.parse(f)
		if file == nil {
			return nil
		}
		files = append(files, file)
		for i, imp := range f.Imports {
			targets := c.index.ImportTargets(ir.ImportItemRef(f.Path, i, -1))
			if len(targets) == 1 && c.index.Entities[targets[0]].Kind == "Package" {
				imports.roots[imp.Path] = targets[0]
				if imp.Alias == "." {
					dotImports[dotImport{f.Path, targets[0]}] = true
				}
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	info := types.Info{
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Instances:  map[*ast.Ident]types.Instance{},
		Uses:       map[*ast.Ident]types.Object{},
	}
	// +why=Recovery can pick the first of two conflicting declarations.
	// Keep the snapshot binder's candidates in that case. An unrelated
	// missing import need not discard a successfully checked local selection.
	conflict := false
	cfg := types.Config{Importer: imports, Error: func(err error) {
		if e, ok := err.(types.Error); ok && !e.Soft {
			if _, decl := c.decls[e.Pos]; decl {
				conflict = true
			}
		}
	}}
	pkg, err := cfg.Check(c.index.Entities[view.root].QualifiedName, c.fset, files, &info)
	if conflict || c.ctx.Err() != nil {
		return nil
	}
	site := func(id *ast.Ident) (ir.SourceLocation, bool) {
		at := c.site(id)
		return at, strings.HasSuffix(at.Path, "_test.go") == view.tests
	}
	for _, file := range files {
		for _, d := range file.Decls {
			if c.ctx.Err() != nil {
				return nil
			}
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Type.Results == nil {
				continue
			}
			if fn.Type.TypeParams == nil && (fn.Recv.NumFields() == 0 || info.Instances[operandName(fn.Recv.List[0].Type)].TypeArgs.Len() == 0) {
				continue
			}
			c.resultParameters(pkg, &info, fn, err != nil)
		}
	}
	for expr, selection := range info.Selections {
		if c.ctx.Err() != nil {
			return nil
		}
		if at, ok := site(expr.Sel); ok {
			c.selected[at] = selection
		}
	}
	for id, obj := range info.Uses {
		if c.ctx.Err() != nil {
			return nil
		}
		switch obj.(type) {
		case *types.TypeName:
			// +spec=Unqualified names from dot imports keep their SDK
			// identity, including in production declarations read by tests.
			// +link=component://docs/compiler.md#不完整的泛型结果
			if len(dotImports) == 0 || obj.Pkg() == nil || obj.Pkg() == pkg {
				continue
			}
			at, _ := site(id)
			ref := c.decls[obj.Pos()]
			if ref.IsDeclaration() && c.index.Entities[ref].IsType() && dotImports[dotImport{at.Path, c.index.Roots[ref.Path]}] {
				c.pending[at] = ref
			}
		case *types.Func, *types.Var:
			t := obj.Type()
			instance, instantiated := info.Instances[id]
			if instantiated {
				t = instance.Type
			}
			sig, ok := t.Underlying().(*types.Signature)
			if !ok {
				continue
			}
			if at, ok := site(id); ok && c.selected[at] == nil {
				fn, _ := obj.(*types.Func)
				c.callables[at] = checkedCallable{signature: sig, function: fn, arguments: instance.TypeArgs}
			}
		}
	}
	c.packages[view] = pkg
	return pkg
}

func (c *selectorChecker) site(id *ast.Ident) ir.SourceLocation {
	pos := c.fset.PositionFor(id.Pos(), false)
	return ir.SourceLocation{Path: pos.Filename, Span: Span{Start: pos.Offset, End: pos.Offset + len(id.Name)}}
}

// +spec=The original function or concrete method owns each type parameter
// in its result, including renamed receiver parameters used only by tests.
// +link=component://docs/compiler.md#不完整的泛型结果
func (c *selectorChecker) resultParameters(pkg *types.Package, info *types.Info, fn *ast.FuncDecl, partial bool) {
	owner := c.site(fn.Name)
	ast.PreorderStack(fn.Type.Results, nil, func(n ast.Node, stack []ast.Node) bool {
		if _, qualified := n.(*ast.SelectorExpr); qualified {
			return false
		}
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		obj := info.Uses[id]
		if obj == nil && partial {
			if field, ok := stack[len(stack)-1].(*ast.Field); ok && field.Type != id {
				return false
			}
			// An invalid alias can cause the checker to skip its type arguments.
			use := types.Info{Uses: map[*ast.Ident]types.Object{}}
			if types.CheckExpr(c.fset, pkg, id.Pos(), id, &use) == nil {
				obj = use.Uses[id]
			}
		}
		if name, ok := obj.(*types.TypeName); ok {
			if p, ok := name.Type().(*types.TypeParam); ok {
				c.params[c.site(id)] = ir.TypeParameter{Owner: owner, Slot: p.Index()}
			}
		}
		return false
	})
}

// Follow the SDK's embedding path to the receiver that owns the
// selection. The final index identifies the field or method itself.
func selectionReceiver(s *types.Selection) types.Type {
	recv := s.Recv()
	path := s.Index()
	for _, i := range path[:len(path)-1] {
		if ptr, ok := recv.Underlying().(*types.Pointer); ok {
			recv = ptr.Elem()
		}
		recv = recv.Underlying().(*types.Struct).Field(i).Type()
	}
	return recv
}

// +spec=An embedded interface can contribute several declarations for
// one SDK method. An explicit declaration cuts off only its own branch.
// +link=component://docs/compiler.md#go-成员选择
func (c *selectorChecker) visitOrigins(s *types.Selection, visit func(types.Object, bool) error) error {
	promoted := len(s.Index()) > 1
	fn, ok := s.Obj().(*types.Func)
	if !ok || !types.IsInterface(fn.Signature().Recv().Type()) {
		return visit(s.Obj(), promoted)
	}
	recv := selectionReceiver(s)

	seen := map[*types.Interface]bool{}
	declared := map[token.Pos]bool{}
	queue := []types.Type{recv}
next:
	for len(queue) > 0 {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		iface, _ := queue[0].Underlying().(*types.Interface)
		queue = queue[1:]
		if iface == nil || seen[iface] {
			continue
		}
		seen[iface] = true
		for method := range iface.ExplicitMethods() {
			if method.Id() != fn.Id() {
				continue
			}
			// Equal method sets do not identify the declaring interface.
			// Only an explicit method on the root can be a direct selection.
			if iface == recv.Underlying() {
				inherited := promoted || !types.Identical(method.Signature().Recv().Type(), recv)
				return visit(method, inherited)
			}
			if !declared[method.Pos()] && types.Identical(method.Type(), fn.Type()) {
				declared[method.Pos()] = true
				if err := visit(method, true); err != nil {
					return err
				}
			}
			continue next
		}
		for embedded := range iface.EmbeddedTypes() {
			queue = append(queue, embedded)
		}
	}
	return nil
}
