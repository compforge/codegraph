package golang

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

// Only detached source identities leave this build. The extraction cache
// never owns the FileSet or a package checked against another snapshot.
type checker struct {
	inferenceState
	ctx             context.Context
	index           *packageIndex
	fset            *token.FileSet
	decls           map[token.Pos]Ref
	selected        map[ir.SourceLocation]*types.Selection
	defs            map[Ref]types.Object
	selectionGaps   map[ir.SourceLocation]selectionGap
	keys            map[ir.SourceLocation]literalKey
	applications    map[ir.SourceLocation]application
	productionTypes map[types.Type]types.Type
	literals        map[ir.SourceLocation]types.Type
	ambiguous       map[types.Object]bool
	methodSets      map[types.Type]*types.MethodSet
}

// Binding and inference consume these SDK identities. Later passes use the
// bindings, types and selections in the semantic graph.
// +link=component://docs/frontend/go.md#检查器的生命周期
type inferenceState struct {
	packages  map[packageView]*types.Package
	merged    map[ir.SourceLocation]mergedMethod
	instances map[ir.SourceLocation]types.Instance
	results   map[types.Type]*GoType
	params    map[ir.SourceLocation]ir.TypeParameter
	uses      map[ir.SourceLocation]types.Object
}

func (s *inferenceState) Release() { *s = inferenceState{} }

func (c *checker) Release() {
	if c.index != nil {
		c.index.Release()
	}
	*c = checker{}
}

type mergedMethod struct {
	methods  []*types.Func
	conflict bool
}

// When SDK error recovery picks a representative, only a signature
// supported by all usable declarations can identify the method.
func (m mergedMethod) commonSignature() *types.Signature {
	if !m.conflict {
		return m.methods[0].Signature()
	}
	var common *types.Signature
next:
	for _, fn := range m.methods {
		sig := fn.Signature()
		for i := range sig.Results().Len() {
			if types.Unalias(sig.Results().At(i).Type()) == types.Typ[types.Invalid] {
				continue next
			}
		}
		if common != nil && !types.Identical(common, sig) {
			return nil
		}
		common = sig
	}
	return common
}

type packageView struct {
	root  Ref
	tests bool
}

// Receiver binding is the first pass that needs SDK data.
// +link=component://docs/resource.md#计算与释放契约
func (c *checker) init(ctx context.Context, index *ir.Index) error {
	packages := &packageIndex{Index: index}
	if err := packages.Analyze(ctx); err != nil {
		return err
	}
	*c = checker{
		inferenceState: inferenceState{
			packages:  map[packageView]*types.Package{},
			merged:    map[ir.SourceLocation]mergedMethod{},
			instances: map[ir.SourceLocation]types.Instance{},
			results:   map[types.Type]*GoType{},
			params:    map[ir.SourceLocation]ir.TypeParameter{},
			uses:      map[ir.SourceLocation]types.Object{},
		},
		ctx:             ctx,
		index:           packages,
		fset:            token.NewFileSet(),
		decls:           map[token.Pos]Ref{},
		selected:        map[ir.SourceLocation]*types.Selection{},
		defs:            map[Ref]types.Object{},
		selectionGaps:   map[ir.SourceLocation]selectionGap{},
		keys:            map[ir.SourceLocation]literalKey{},
		applications:    map[ir.SourceLocation]application{},
		productionTypes: map[types.Type]types.Type{},
		literals:        map[ir.SourceLocation]types.Type{},
		ambiguous:       map[types.Object]bool{},
		methodSets:      map[types.Type]*types.MethodSet{},
	}
	return nil
}

// +spec=Charge every selector query and each accepted
// declaration before publication, including when the package is cached.
// +link=component://docs/frontend/go.md#go-成员选择
func (c *checker) project(g *ir.Graph, at ir.SourceLocation, hints []*GoType, limit int) (bool, error) {
	if err := g.Values.Charge(1); err != nil {
		return false, err
	}
	if err := c.ctx.Err(); err != nil {
		return false, err
	}
	if c.fromMergedResult(at.Path, hints, true) {
		return false, nil
	}
	if c.selectionGaps[at] == illegalSelection {
		g.Selections[at] = ir.Selection{Known: true}
		return true, nil
	}
	selection := c.selected[at]
	if selection == nil {
		return false, nil
	}
	var members []ir.MethodTarget
	add := func(obj types.Object, inherited bool) error {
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
	}
	if merged, ok := c.merged[at]; ok {
		sig := merged.commonSignature()
		if sig == nil {
			g.Selections[at] = ir.Selection{Known: true, Receiver: c.typeIdentity(selection.Recv())}
			return true, nil
		}
		declared := map[token.Pos]bool{}
		for _, method := range merged.methods {
			if !declared[method.Pos()] && (!merged.conflict || types.Identical(method.Type(), sig)) {
				declared[method.Pos()] = true
				if err := add(method, true); err != nil {
					return false, err
				}
			}
		}
	} else {
		inherited := len(selection.Index()) > 1
		if fn, ok := selection.Obj().(*types.Func); ok && types.IsInterface(fn.Signature().Recv().Type()) {
			// An anonymous embedding may share the entire method set.
			owner := fn.Signature().Recv().Type()
			inherited = inherited || owner.Underlying() != selection.Recv().Underlying() || !types.Identical(owner, selection.Recv())
		}
		if err := add(selection.Obj(), inherited); err != nil {
			return false, err
		}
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

func (c *checker) typeIdentity(t types.Type) ir.Type {
	if named := namedReceiver(t); named != nil && !c.ambiguous[named.Obj()] {
		ref := c.decls[named.Obj().Pos()]
		if ref.IsDeclaration() && c.index.Entities[ref].IsType() {
			return ir.Type{Symbol: c.index.SymbolOf(ref).ID, Confidence: ir.Constrained}
		}
	}
	return ir.Type{}
}

// +spec=Compare receiver identities after projection. Pair[A] and Pair[B]
// can supply the same field but disagree about its value's methods.
// +link=component://docs/frontend/go.md#不完整的泛型结果
func (c *checker) conflictingReceivers(path string, values ir.TypeSet, ns *NamespaceIndex) bool {
	var previous Ref
	for _, value := range values {
		source := c.index.Files[value.Structural.Path]
		refs := goNamedTypeRefs(source, typeShape(value.Structural.Shape), c.index.Files, ns)
		if len(refs) != 1 {
			continue
		}
		ref := refs[0]
		if target, ok := c.index.ResolveTypeAlias(ref); ok {
			ref = target
		} else if d := c.index.Files[ref.Path].Declarations[ref.Declaration]; d.Kind == "type_alias" {
			// The SDK also understands aliases of pointers and instantiated types.
			root := c.index.Roots[ref.Path]
			view := packageView{root: root, tests: root == c.index.Roots[path] && strings.HasSuffix(path, "_test.go")}
			pkg := c.packages[view]
			if pkg == nil {
				continue
			}
			obj := pkg.Scope().Lookup(d.Name)
			if obj == nil {
				continue
			}
			ref = c.typeIdentity(obj.Type()).Symbol.Anchor
			if !ref.IsDeclaration() {
				continue
			}
		}
		if previous.IsDeclaration() && previous != ref {
			return true
		}
		previous = ref
	}
	return false
}

// +spec=The SDK supplies the signature at the call or its stable source.
// A function type establishes result slots, never a runtime target.
// +link=component://docs/frontend/go.md#go-成员选择
func (c *checker) resultType(at ir.SourceLocation, slot int) *GoType {
	t := c.instances[at].Type
	if sel := c.selected[at]; sel != nil {
		t = sel.Type()
	} else if obj := c.uses[at]; t == nil && obj != nil {
		t = obj.Type()
	}
	sig := signatureOf(t)
	if sig == nil || slot >= sig.Results().Len() {
		return nil
	}
	return c.resultShape(sig.Results().At(slot).Type())
}

// +spec=An invalid result does not invalidate the SDK's choice of callable
// or its type arguments. Each origin binds its own receiver parameters.
// +link=component://docs/frontend/go.md#go-成员选择
func (c *checker) appliedResult(at ir.SourceLocation, slot int, methods *methodIndex, origin *types.Func) (ir.Type, error) {
	fn, _ := c.uses[at].(*types.Func)
	args := c.instances[at].TypeArgs
	var target, owner Ref
	if sel := c.selected[at]; sel != nil {
		obj := sel.Obj()
		if origin != nil {
			obj = origin
		}
		target = c.decls[obj.Pos()]
		owner = target
		var named *types.Named
		fn, _ = obj.(*types.Func)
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
		// +link=component://docs/frontend/go.md#不完整的泛型结果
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
func (c *checker) resultShape(t types.Type) *GoType {
	if t == nil {
		return nil
	}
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
			// +link=component://docs/frontend/go.md#go-成员选择
			for arg := range typ.TypeArgs().Types() {
				child := c.resultShape(arg)
				shape.Arguments = append(shape.Arguments, child)
				shape.partial = shape.partial || child == nil || child.partial
			}
		}
	}
	c.results[t] = shape
	return shape
}

// One loader shares syntax between production, test and recursively imported
// packages. The checker has no reference back to the loader or its ASTs.
// +link=component://docs/frontend/go.md#检查器的生命周期
type packageLoader struct {
	*checker
	files     map[string]*ast.File
	libraries map[string]*types.Package
}

func (c *checker) loader() *packageLoader {
	return &packageLoader{checker: c, files: make(map[string]*ast.File), libraries: make(map[string]*types.Package)}
}

// +spec=Admitted production packages take precedence over signature models.
// Never load host packages or test declarations to fill missing source.
// +link=component://docs/frontend/go.md#语言能力与限制
type packageImports struct {
	loader *packageLoader
	roots  map[string]Ref
}

func (i packageImports) Import(path string) (*types.Package, error) {
	if root, ok := i.roots[path]; ok {
		if pkg := i.loader.check(packageView{root: root}); pkg != nil {
			return pkg, nil
		}
	} else if src := librarySignatures[path]; src != "" {
		return i.loader.library(path, src)
	}
	return nil, fmt.Errorf("package %q unavailable in snapshot", path)
}

func (c *packageLoader) parse(f Facts) *ast.File {
	if file := c.files[f.Path]; file != nil {
		return file
	}
	file, err := parser.ParseFile(c.fset, f.Path, f.Source, parser.SkipObjectResolution)
	if err != nil || c.ctx.Err() != nil {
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

func (c *packageLoader) check(view packageView) *types.Package {
	if pkg, seen := c.packages[view]; seen {
		return pkg
	}
	// Recursive imports see an unavailable package, never a half-built scope.
	c.packages[view] = nil
	var files []*ast.File
	imports := packageImports{loader: c, roots: map[string]Ref{}}
	for path := range c.index.packageFiles(view) {
		if c.ctx.Err() != nil {
			return nil
		}
		f := c.index.Files[path]
		file := c.parse(f)
		if file == nil {
			return nil
		}
		files = append(files, file)
		for i, imp := range f.Imports {
			ids := c.index.imports[ir.ImportItemRef(f.Path, i, -1)]
			if len(ids) != 1 {
				continue
			}
			target := c.index.Edges[ids[0]].Target
			if c.index.Entities[target].Kind == "Package" {
				imports.roots[imp.Path] = target
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	info := types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Implicits:  map[ast.Node]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Instances:  map[*ast.Ident]types.Instance{},
		Uses:       map[*ast.Ident]types.Object{},
	}
	var diagnostics diagnosticPositions
	cfg := types.Config{Importer: imports, Error: func(err error) {
		if e, ok := err.(types.Error); ok && e.Pos.IsValid() {
			diagnostics = append(diagnostics, e.Pos)
		}
	}}
	pkg, err := cfg.Check(c.index.Entities[view.root].QualifiedName, c.fset, files, &info)
	if c.ctx.Err() != nil {
		return nil
	}
	slices.Sort(diagnostics)
	c.conflictingDeclarations(pkg, &info, files)
	site := func(id *ast.Ident) (ir.SourceLocation, bool) {
		at := c.site(id)
		return at, strings.HasSuffix(at.Path, "_test.go") == view.tests
	}
	for _, file := range files {
		path := c.site(file.Name).Path
		if strings.HasSuffix(path, "_test.go") != view.tests {
			continue
		}
		c.indexFile(pkg, &info, file, diagnostics)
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
		if at, ok := site(expr.Sel); ok && !c.ambiguous[selection.Obj()] && !c.ambiguousType(selection.Recv()) {
			c.selected[at] = selection
			if origins := c.interfaceMethods(selectionReceiver(selection), selection.Obj()); len(origins) > 1 {
				merged := mergedMethod{methods: origins}
				for _, method := range origins {
					if !types.Identical(method.Type(), selection.Obj().Type()) {
						merged.conflict = true
						break
					}
				}
				c.merged[at] = merged
			}
		}
	}
	for id, obj := range info.Uses {
		if c.ctx.Err() != nil {
			return nil
		}
		at, ok := site(id)
		if !ok || c.ambiguous[obj] {
			continue
		}
		c.uses[at] = obj
		if instance, ok := info.Instances[id]; ok && signatureOf(instance.Type) != nil {
			c.instances[at] = instance
		}
	}
	c.packages[view] = pkg
	return pkg
}

func (c *checker) site(id *ast.Ident) ir.SourceLocation {
	pos := c.fset.PositionFor(id.Pos(), false)
	return ir.SourceLocation{Path: pos.Filename, Span: Span{Start: pos.Offset, End: pos.Offset + len(id.Name)}}
}

// +spec=The original function or concrete method owns each type parameter
// in its result, including renamed receiver parameters used only by tests.
// +link=component://docs/frontend/go.md#不完整的泛型结果
func (c *checker) resultParameters(pkg *types.Package, info *types.Info, fn *ast.FuncDecl, partial bool) {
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

// +spec=Every distinct interface instance contributes its own result
// operands. Deduplicate by source position only when publishing methods.
// +link=component://docs/frontend/go.md#go-成员选择
func (c *checker) interfaceMethods(receiver types.Type, obj types.Object) []*types.Func {
	fn, ok := obj.(*types.Func)
	if !ok || !types.IsInterface(fn.Signature().Recv().Type()) {
		return nil
	}
	var methods []*types.Func
	seen := map[*types.Interface]bool{}
	queue := []types.Type{receiver}
next:
	for len(queue) > 0 {
		if c.ctx.Err() != nil {
			return nil
		}
		iface, _ := queue[0].Underlying().(*types.Interface)
		queue = queue[1:]
		if iface == nil || seen[iface] {
			continue
		}
		seen[iface] = true
		for method := range iface.ExplicitMethods() {
			if method.Id() == fn.Id() {
				methods = append(methods, method)
				continue next
			}
		}
		for embedded := range iface.EmbeddedTypes() {
			queue = append(queue, embedded)
		}
	}
	return methods
}
