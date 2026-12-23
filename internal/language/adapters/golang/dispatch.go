package golang

import (
	"context"
	"go/types"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/ir"
)

// Only observed arguments to resolved package functions provide positional
// evidence. No instance flow is implied by a shared parameter type.
func (c *checker) arguments(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		caller := g.Scope.Files[path]
		for site, syntax := range g.CandidateCalls(caller) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(site.Targets) != 1 {
				continue
			}
			call := site.Targets[0]
			if call.Basis != "imported_function" && call.Basis != "package_function" {
				continue
			}
			at := ir.SourceLocation{Path: path, Span: syntax.Span}
			app := c.applications[at]
			for slot, actual := range app.arguments {
				if !validType(actual) || types.IsInterface(actual) || c.incomplete(actual) {
					continue
				}
				param := app.signature.Params().At(slot).Type()
				iface := c.contract(param)
				if iface == nil || c.incomplete(param) || !types.AssignableTo(actual, param) {
					continue
				}
				p, a := c.typeIdentity(param).Symbol.Anchor, c.typeIdentity(actual).Symbol.Anchor
				if !p.IsDeclaration() || !a.IsDeclaration() {
					continue
				}
				if len(g.Arguments) >= g.Remaining(limit) {
					return ErrEdgeLimit
				}
				b := ir.ArgumentBinding{Site: at, Callee: call.Target, Slot: slot}
				g.Arguments = append(g.Arguments, ir.InterfaceArgument{ArgumentBinding: b, ParameterType: p, ArgumentType: a})
			}
		}
	}
	return flow.BindArguments(ctx, g, paths, limit)
}

type dispatchTarget struct {
	parameter types.Type
	origin    *types.Var
	method    Ref
	testOnly  bool
	injection ir.SourceLocation
}

// +spec=An interface argument supports a possible implementation, never an exact dispatch.
// +link=component://docs/compiler.md
func (c *checker) dispatch(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	candidates := map[Ref][]dispatchTarget{}
	count := 0
	for _, arg := range g.Arguments {
		if err := ctx.Err(); err != nil {
			return err
		}
		app := c.applications[arg.Site]
		formal := app.signature.Params().At(arg.Slot)
		param := formal.Type()
		var origin *types.Var
		if !types.Identical(formal.Origin().Type(), param) {
			origin = formal.Origin()
		}
		pairs, quality := c.match(app.arguments[arg.Slot], param.Underlying().(*types.Interface))
		if quality != ir.Constrained {
			continue
		}
		for _, pair := range pairs {
			entry := dispatchTarget{
				parameter: param, origin: origin, method: pair.implementation,
				testOnly:  strings.HasSuffix(arg.Site.Path, "_test.go") || strings.HasSuffix(pair.implementation.Path, "_test.go"),
				injection: arg.Site,
			}
			contract := pair.requirement
			if slices.ContainsFunc(candidates[contract], func(old dispatchTarget) bool {
				return old.method == entry.method && old.origin == origin && old.testOnly == entry.testOnly && types.Identical(old.parameter, param)
			}) {
				continue
			}
			if count >= g.Remaining(limit) {
				return ErrEdgeLimit
			}
			candidates[contract] = append(candidates[contract], entry)
			count++
		}
	}
	for _, path := range paths {
		for site, syntax := range g.CandidateCalls(g.Scope.Files[path]) {
			if err := ctx.Err(); err != nil {
				return err
			}
			seen := map[Ref]bool{}
			for _, call := range site.Targets {
				for _, target := range candidates[call.Target] {
					if !c.matchesReceiver(g.Scope.Files[path], syntax, target) {
						continue
					}
					if seen[target.method] || target.testOnly && !strings.HasSuffix(path, "_test.go") {
						continue
					}
					seen[target.method] = true
					proof := ir.UseBinding{Target: target.method, Confidence: ir.Speculative, Basis: "interface_argument", Location: &target.injection}
					if err := g.BindCall(site, limit, proof); err != nil {
						return err
					}
				}
			}
		}
	}
	return c.dispatchFields(ctx, g, paths, &NamespaceIndex{Index: g.Index, names: g.Names}, limit)
}

// A method declaration may occur in distinct named interfaces or
// instantiations. It cannot carry injections across receiver identities.
func (c *checker) matchesReceiver(f Facts, call ir.Call, target dispatchTarget) bool {
	path := f.Path
	matches := func(span Span) bool {
		sel := c.selected[ir.SourceLocation{Path: path, Span: span}]
		if sel == nil {
			return false
		}
		receiver := selectionReceiver(sel)
		if types.Identical(receiver, target.parameter) {
			return true
		}
		if target.origin != nil && types.Identical(receiver, target.origin.Type()) {
			return c.parameterReceiver(f, call.Span, span, target.origin)
		}
		if target.testOnly || !strings.HasSuffix(path, "_test.go") {
			return false
		}
		return !c.incomplete(receiver) && types.Identical(c.productionType(receiver), target.parameter)
	}
	if matches(call.NameSpan) {
		return true
	}
	for _, m := range usage(call.Extension).Methods {
		if matches(m.at) {
			return true
		}
	}
	for _, hint := range call.Targets {
		if matches(hint.NameSpan) {
			return true
		}
	}
	return false
}

// +spec=An open receiver needs the exact parameter specialized at the
// injection site. Only a stable receiver has an alias back to that entry.
// +link=component://docs/languages.md#go
func (c *checker) parameterReceiver(f Facts, call, selector Span, origin *types.Var) bool {
	if f.Values == nil {
		return false
	}
	expr := f.Values.Values[call]
	if expr.Op != ir.MethodResult || expr.Selector != selector {
		return false
	}
	alias := f.Values.Values[expr.Input]
	pos := c.fset.PositionFor(origin.Pos(), false)
	return alias.Op == ir.AliasValue && pos.Filename == f.Path && alias.Input.Start == pos.Offset
}

// +spec=Project a test receiver into the production checker by declaration
// position. The SDK compares the resulting types, including aliases and
// nested type arguments, independently of where an injection was observed.
// +link=component://docs/languages.md#go
func (c *checker) productionType(t types.Type) types.Type {
	t = types.Unalias(t)
	if typ := c.productionTypes[t]; typ != nil {
		return typ
	}
	// A test-only or ambiguous declaration keeps its distinct identity.
	c.productionTypes[t] = t
	var result types.Type
	switch x := t.(type) {
	case *types.Named:
		obj, ok := c.defs[c.decls[x.Obj().Pos()]].(*types.TypeName)
		if !ok || obj.Pos() != x.Obj().Pos() || c.ambiguous[x.Obj()] || obj.IsAlias() {
			return t
		}
		result = obj.Type()
		if x.TypeArgs().Len() > 0 {
			args := make([]types.Type, 0, x.TypeArgs().Len())
			for arg := range x.TypeArgs().Types() {
				args = append(args, c.productionType(arg))
			}
			instance, err := types.Instantiate(nil, result, args, true)
			if err != nil {
				return t
			}
			result = instance
		}
	case *types.Pointer:
		result = types.NewPointer(c.productionType(x.Elem()))
	case *types.Slice:
		result = types.NewSlice(c.productionType(x.Elem()))
	case *types.Array:
		result = types.NewArray(c.productionType(x.Elem()), x.Len())
	case *types.Chan:
		result = types.NewChan(x.Dir(), c.productionType(x.Elem()))
	case *types.Map:
		result = types.NewMap(c.productionType(x.Key()), c.productionType(x.Elem()))
	case *types.Struct:
		var fields []*types.Var
		var tags []string
		for field := range x.Fields() {
			tags = append(tags, x.Tag(len(fields)))
			fields = append(fields, types.NewField(field.Pos(), field.Pkg(), field.Name(), c.productionType(field.Type()), field.Embedded()))
		}
		result = types.NewStruct(fields, tags)
	case *types.Signature:
		tuple := func(slots *types.Tuple) *types.Tuple {
			var vars []*types.Var
			for v := range slots.Variables() {
				vars = append(vars, types.NewVar(v.Pos(), v.Pkg(), v.Name(), c.productionType(v.Type())))
			}
			return types.NewTuple(vars...)
		}
		result = types.NewSignatureType(nil, nil, nil, tuple(x.Params()), tuple(x.Results()), x.Variadic())
	case *types.Interface:
		if !x.IsMethodSet() {
			return t
		}
		var methods []*types.Func
		for m := range x.Methods() {
			sig := c.productionType(m.Signature()).(*types.Signature)
			methods = append(methods, types.NewFunc(m.Pos(), m.Pkg(), m.Name(), sig))
		}
		result = types.NewInterfaceType(methods, nil).Complete()
	default:
		return t
	}
	c.productionTypes[t] = result
	return result
}

func (c *checker) dispatchFields(ctx context.Context, g *ir.Graph, paths []string, ns *NamespaceIndex, limit int) error {
	r := callbackResolver{
		ctx: ctx, graph: g, applications: c.applications,
		owners:   make(map[ir.SourceLocation]ir.Ref),
		unsafe:   make(map[ir.SourceLocation]bool),
		resolved: make(map[callbackRead][]ir.UseBinding),
	}
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for span, obj := range f.Values.Literals {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := g.ChargeFlow(1 + len(obj.Fields)); err != nil {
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
			if len(refs) == 1 && completeStruct(g, refs[0], obj) {
				r.owners[site] = refs[0]
			}
		}
		for source, uses := range f.Values.ReceiverUses {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := g.ChargeFlow(len(uses)); err != nil {
				return err
			}
			for _, use := range uses {
				if _, ok := directField(g, ir.SourceLocation{Path: path, Span: use}); !ok {
					r.unsafe[ir.SourceLocation{Path: path, Span: source}] = true
					break
				}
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
			field, ok := directField(g, at)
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
				r.owners[at] = ir.DeclarationRef(field.Path, decl.Parent)
			}
		}
	}
	return r.dispatch(paths, limit)
}

// A keyed literal may initialize an embedded field itself, but not
// a member promoted from it. Both kinds of direct fields are indexed.
func completeStruct(g *ir.Graph, owner ir.Ref, obj ir.ObjectLiteral) bool {
	decls := g.Scope.Files[owner.Path].Declarations
	if decls[owner.Declaration].Kind != "struct" {
		return false
	}
	ns := g.Index.Namespace(owner)
	for name := range obj.Fields {
		members := ns.Members(name)
		if len(members) != 1 || !members[0].IsDeclaration() || members[0].Path != owner.Path {
			return false
		}
		d := decls[members[0].Declaration]
		if d.Kind != "field" || d.Parent != owner.Declaration {
			return false
		}
	}
	return true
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

func directField(g *ir.Graph, at ir.SourceLocation) (ir.Ref, bool) {
	members := g.Selections[at].Members
	if len(members) != 1 || members[0].Inherited {
		return ir.Ref{}, false
	}
	ref := members[0].Ref
	decl := g.Scope.Files[ref.Path].Declarations[ref.Declaration]
	return ref, decl.Kind == "field" && decl.Parent >= 0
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
	if names := ns.names[ir.SourceLocation{Path: source.Path, Span: hint.Site}].Targets; len(names) == 1 && ns.Entities[names[0].Ref].IsType() {
		return []Ref{names[0].Ref}
	}
	var out []Ref
	for _, target := range goTypeTargets(source, hint.Name, hint.Module, files, ns) {
		out = append(out, target.Ref)
	}
	return out
}
