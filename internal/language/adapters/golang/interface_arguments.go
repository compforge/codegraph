package golang

import (
	"context"
	"go/types"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Only a checked assignment to a resolved package function supplies
// an interface argument. General callback inputs follow their own flow rules.
// +link=component://docs/analysis.md#接口实参分派
func (c *checker) arguments(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	// Slots are bounded by the allowance on entry. Callback bindings spend
	// evidence before we expand any interface method sets.
	slotLimit := g.Remaining(limit)
	if err := flow.BindArguments(ctx, g, paths, limit); err != nil {
		return err
	}
	candidateLimit := g.Remaining(limit)
	var dispatch ir.InterfaceDispatch
	instances := dispatchTypes{byName: make(map[*types.TypeName][]dispatchType)}
	type assignment struct{ actual, parameter ir.DispatchTypeID }
	methods := make(map[assignment][]ir.MethodImplementation)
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
				formal := app.signature.Params().At(slot)
				param := formal.Type()
				iface := c.contract(param)
				if iface == nil || c.incomplete(param) || !types.AssignableTo(actual, param) {
					continue
				}
				parameterType, argumentType := c.typeIdentity(param).Symbol.Anchor, c.typeIdentity(actual).Symbol.Anchor
				if !parameterType.IsDeclaration() || !argumentType.IsDeclaration() {
					continue
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if len(dispatch.Arguments) >= slotLimit {
					return ErrEdgeLimit
				}
				// Share the complete mapping across repeated injections. Preserve
				// pointer method sets and every instantiated type argument.
				key := assignment{instances.intern(actual), instances.intern(param)}
				pairs, known := methods[key]
				if !known {
					matched, quality := c.match(actual, iface)
					if quality == ir.Constrained {
						pairs = matched
					}
					methods[key] = pairs
				}
				arg := ir.InterfaceArgument{
					ArgumentBinding:   ir.ArgumentBinding{Site: at, Callee: call.Target, Slot: slot},
					ParameterType:     parameterType,
					ArgumentType:      argumentType,
					ParameterInstance: key.parameter,
					Methods:           pairs,
					TestOnly:          strings.HasSuffix(path, "_test.go"),
				}
				if origin := formal.Origin(); !types.Identical(origin.Type(), param) {
					pos := c.fset.PositionFor(origin.Pos(), false)
					arg.OpenParameterType = instances.intern(origin.Type())
					arg.ParameterOrigin = ir.ParameterOrigin{Path: pos.Filename, Offset: pos.Offset}
				}
				if err := dispatch.AddArgument(ctx, arg, candidateLimit); err != nil {
					return err
				}
			}
		}
	}
	g.InterfaceDispatch = dispatch
	if dispatch.CandidateCount == 0 {
		return ctx.Err()
	}
	return c.projectInterfaceCalls(ctx, g, paths, &instances)
}

func (c *checker) projectInterfaceCalls(ctx context.Context, g *ir.Graph, paths []string, instances *dispatchTypes) error {
	dispatch := &g.InterfaceDispatch
	dispatch.Calls = make(map[string][]ir.InterfaceCall)
	for _, path := range paths {
		f := g.Scope.Files[path]
		for i, site := range g.Calls[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			// Only the direct calls pass has bound targets here. Its CandidateCalls
			// iteration already excluded external calls.
			if !slices.ContainsFunc(site.Targets, func(p ir.UseBinding) bool { return len(dispatch.ByMethod[p.Target]) != 0 }) {
				continue
			}
			call := ir.InterfaceCall{CallIndex: i, InTest: strings.HasSuffix(path, "_test.go")}
			call.Receivers = c.interfaceReceivers(f, f.Calls[site.Ordinal], instances, call.InTest)
			if len(call.Receivers) > 0 {
				dispatch.Calls[path] = append(dispatch.Calls[path], call)
			}
		}
	}
	return ctx.Err()
}

// Intern only the types of observed interface assignments. A selector can look up an instance
// but cannot create evidence of an assignment.
type dispatchTypes struct {
	byName map[*types.TypeName][]dispatchType
	next   ir.DispatchTypeID
}

type dispatchType struct {
	typ types.Type
	id  ir.DispatchTypeID
}

func dispatchTypeName(t types.Type) *types.TypeName {
	// A pointer and a value may share a declaration bucket. The full
	// types.Identical comparison below keeps their method sets distinct.
	if named := namedReceiver(t); named != nil {
		return named.Origin().Obj()
	}
	if typ, ok := types.Unalias(t).(*types.TypeParam); ok {
		return typ.Obj()
	}
	return nil
}

func (instances *dispatchTypes) lookup(t types.Type) ir.DispatchTypeID {
	for _, entry := range instances.byName[dispatchTypeName(t)] {
		if types.Identical(t, entry.typ) {
			return entry.id
		}
	}
	return 0
}

func (instances *dispatchTypes) intern(t types.Type) ir.DispatchTypeID {
	if id := instances.lookup(t); id != 0 {
		return id
	}
	name := dispatchTypeName(t)
	instances.next++
	instances.byName[name] = append(instances.byName[name], dispatchType{t, instances.next})
	return instances.next
}

func (c *checker) interfaceReceivers(f Facts, call ir.Call, instances *dispatchTypes, test bool) []ir.InterfaceReceiver {
	var receivers []ir.InterfaceReceiver
	add := func(selector Span) {
		sel := c.selected[ir.SourceLocation{Path: f.Path, Span: selector}]
		if sel == nil {
			return
		}
		t := selectionReceiver(sel)
		r := ir.InterfaceReceiver{Instance: instances.lookup(t)}
		if test && !c.incomplete(t) {
			r.ProductionInstance = instances.lookup(c.productionType(t))
		}
		if r.Instance == 0 && r.ProductionInstance == 0 {
			return
		}
		// An open receiver can be specialized only through a stable alias
		// to its own parameter. Method values also carry selector evidence.
		if f.Values != nil {
			expr := f.Values.Values[call.Span]
			if expr.Op == ir.MethodResult && expr.Selector == selector {
				if alias := f.Values.Values[expr.Input]; alias.Op == ir.AliasValue {
					r.ParameterOrigin = ir.ParameterOrigin{Path: f.Path, Offset: alias.Input.Start}
				}
			}
		}
		if !slices.Contains(receivers, r) {
			receivers = append(receivers, r)
		}
	}
	add(call.NameSpan)
	for _, method := range usage(call.Extension).Methods {
		add(method.at)
	}
	for _, hint := range call.Targets {
		add(hint.NameSpan)
	}
	return receivers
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
