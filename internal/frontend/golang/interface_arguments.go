package golang

import (
	"go/types"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

type interfaceAssignment struct{ actual, parameter ir.DispatchTypeID }
type parameterSpecialization struct {
	instance, open ir.DispatchTypeID
	origin         ir.ParameterOrigin
}

type interfaceProjection struct {
	input                      *ir.CheckedCallInputs
	instances                  dispatchTypes
	methods                    map[interfaceAssignment]int
	byDeclaration              map[[2]ir.Ref]int
	counted                    map[parameterSpecialization]bool
	limit, slots, requirements int
}

func newInterfaceProjection(in *ir.CheckedCallInputs, limit int) interfaceProjection {
	return interfaceProjection{
		input: in, limit: limit,
		instances:     dispatchTypes{byName: make(map[*types.TypeName][]dispatchType)},
		methods:       make(map[interfaceAssignment]int),
		byDeclaration: make(map[[2]ir.Ref]int),
		counted:       make(map[parameterSpecialization]bool),
	}
}

// +spec=The function binding is necessary for a checked injection. A
// selector can still take precedence when the direct call is resolved.
// +link=component://docs/compiler/analysis.md#接口实参分派
func (c *checker) projectSlots(g *ir.Graph, p *interfaceProjection, input *ir.CheckedApplication, q ir.CallOperand, app application) {
	b := g.Resolution.Callables[q.CalleeLocation()]
	if len(b.Targets) != 1 || b.Basis != "imported_function" && b.Basis != "package_function" {
		return
	}
	mandatory := true
	for _, selector := range input.Selectors {
		if selector.Fallback != "" || len(g.Selections[ir.SourceLocation{Path: q.Path, Span: selector.At}].Members) > 0 {
			mandatory = false
			break
		}
	}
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
		key := interfaceAssignment{p.instances.intern(actual), p.instances.intern(param)}
		set, known := p.methods[key]
		if !known {
			pairs, quality := c.match(actual, iface)
			if quality != ir.Constrained {
				pairs = nil
			}
			set = p.internMethods(argumentType, parameterType, pairs)
			p.methods[key] = set
		}
		arg := ir.InterfaceSlot{Slot: slot, MethodSet: set, ParameterType: parameterType,
			ArgumentType: argumentType, ParameterInstance: key.parameter}
		if origin := formal.Origin(); !types.Identical(origin.Type(), param) {
			pos := c.fset.PositionFor(origin.Pos(), false)
			arg.OpenParameterType = p.instances.intern(origin.Type())
			arg.ParameterOrigin = ir.ParameterOrigin{Path: pos.Filename, Offset: pos.Offset}
		}
		input.Slots = append(input.Slots, arg)
		if mandatory && p.exceedsAllowance(arg) {
			p.input.Truncated = true
			return
		}
	}
}

// Type arguments affect assignability, but two complete matches
// can point at the same declarations in every method slot.
func (p *interfaceProjection) internMethods(actual, param ir.Ref, pairs []ir.MethodImplementation) int {
	decls := [2]ir.Ref{actual, param}
	if set, ok := p.byDeclaration[decls]; ok && slices.Equal(p.input.MethodSets[set], pairs) {
		return set
	}
	set := len(p.input.MethodSets)
	p.input.MethodSets = append(p.input.MethodSets, pairs)
	p.byDeclaration[decls] = set
	return set
}

// +spec=Stop expanding SDK method sets only when the retained prefix
// alone must fail. Each specialization needs at least one implementation
// per distinct requirement in its first complete set. Later injections
// may collapse with it. Only argument binding knows the actual allowance.
// +link=component://docs/compiler/analysis.md#接口实参分派
func (p *interfaceProjection) exceedsAllowance(slot ir.InterfaceSlot) bool {
	p.slots++
	key := parameterSpecialization{slot.ParameterInstance, slot.OpenParameterType, slot.ParameterOrigin}
	set := p.input.MethodSets[slot.MethodSet]
	if len(set) > 0 && !p.counted[key] {
		p.counted[key] = true
		required := make(map[ir.Ref]bool, len(set))
		for _, pair := range set {
			required[pair.Requirement] = true
		}
		p.requirements += len(required)
	}
	return p.slots > p.limit || p.requirements > p.limit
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
// +link=component://docs/frontend/go.md#语言能力与限制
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
