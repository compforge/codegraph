package modulecall

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/compiler/analysis/flow"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

type Span = ir.Span

type application struct {
	site   ir.SourceLocation
	target ir.Ref
	parent *application
}

type operand struct {
	ir.SourceLocation
	path     *selector
	frame    *application
	initial  bool
	effectAt ir.SourceLocation // Caller-side invocation, only for write propagation.
}

type selector struct {
	read    ir.SourceLocation
	initial ir.SourceLocation
	name    string
	next    *selector
}

type mutation struct {
	ir.SourceLocation
	key string
}

type callbackSource = ir.CallbackSource[operand]

// Resolver tracks the stores and callable values observed in one analysis.
// Receiver inference and call dispatch each use their own instance.
type Resolver struct {
	ctx       context.Context
	graph     *ir.Graph
	calls     map[ir.SourceLocation]ir.Ref
	inputs    *ir.ArgumentIndex
	callbacks *flow.CallbackSolver[operand]
	writeFacts
	changes      map[ir.SourceLocation]bool
	activeWrites map[operand]bool
	paths        map[selector]*selector
}

// +spec=Only direct, unambiguous calls supply factory bodies. Dispatch
// candidates from one query must never become another query's inputs.
// +link=component://docs/compiler/analysis.md#跨函数值流
func Dispatch(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	writes := NewWriteIndex(g, paths)
	writes.calls = make(map[ir.SourceLocation]ir.Ref)
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if target, ok := ir.SingleCallee(site.Targets); ok {
				writes.calls[ir.SourceLocation{Path: path, Span: call.Span}] = target
			}
		}
	}
	if err := writes.Analyze(ctx); err != nil {
		return err
	}
	defer writes.Release()
	return writes.Resolver(ctx).bindValues(paths, limit, false)
}

// +spec=Direct copies and stored implementations bind during calls.
// An actual argument or factory result needs the later application index.
// +link=component://docs/compiler/analysis.md#函数值绑定
func (r *Resolver) bindValues(paths []string, limit int, direct bool) error {
	ctx, g := r.ctx, r.graph
	for _, path := range paths {
		f := g.Scope.Files[path]
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if site.TargetGap() != ir.MissingTarget || f.Values == nil {
				continue
			}
			expr := f.Values.Values[call.Span]
			if expr.Op != ir.CallResult {
				continue
			}
			// An outside property signature cannot explain dispatch after a store.
			if site.Origin == pkg.OriginExternal && g.Selections[ir.SourceLocation{Path: path, Span: call.CalleeSpan()}].ExternalProperty && r.Changed(path, expr.Input) {
				site.Origin = pkg.OriginUnknown
			}
			q := operand{SourceLocation: ir.SourceLocation{Path: path, Span: expr.Input}}
			if call.Receiver != "" && call.Imported && !g.MemberCallee(path, call).Known {
				// Only a uniquely bound immutable export supplies an initializer.
				decl := g.Resolution.Names[q.SourceLocation].ValueSite
				if decl.End == 0 || decl.Path == path {
					continue
				}
				q.SourceLocation = decl
			}
			candidates, err := r.solver().Resolve(q)
			if err != nil {
				return err
			}
			if len(candidates) == 0 || direct && slices.ContainsFunc(candidates, func(c ir.CallbackCandidate) bool { return c.Basis != "callable_binding" }) {
				continue
			}
			seen := map[ir.CallbackCandidate]bool{}
			for _, c := range candidates {
				if seen[c] {
					continue
				}
				seen[c] = true
				proof := c.Binding()
				if call.Receiver != "" && len(candidates) == 1 && c.Target.IsDeclaration() {
					owner := g.Scope.Files[c.Target.Path].Declarations[c.Target.Declaration]
					if owner.Kind == "property" && owner.Callable && owner.Name == call.Name {
						if err := g.BindCallee(site, ir.BindingTarget{Ref: c.Target, Confidence: proof.Confidence}, limit); err != nil {
							return err
						}
					}
				}
				if err := g.BindCall(site, limit, proof); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

func NewResolver(ctx context.Context, g *ir.Graph) *Resolver {
	r := &Resolver{
		ctx: ctx, graph: g, inputs: &g.Resolution.Arguments,
		changes: map[ir.SourceLocation]bool{}, paths: map[selector]*selector{},
	}
	return r
}

func (r *Resolver) solver() *flow.CallbackSolver[operand] {
	if r.callbacks != nil {
		return r.callbacks
	}
	r.callbacks = flow.NewCallbackSolver(r.ctx, r.graph, flow.CallbackRules[operand]{
		Admit: r.canRead,
		Read:  r.read,
		Argument: func(q operand, at ir.SourceLocation) operand {
			q.SourceLocation = at
			return q
		},
		CycleKey:        cycleKey,
		ChargeCacheHits: true,
	})
	return r.callbacks
}

func (r *Resolver) Candidates(at ir.SourceLocation) ([]ir.CallbackCandidate, error) {
	return r.solver().Resolve(operand{SourceLocation: at})
}

func (r *Resolver) indexWrites(paths []string) error {
	r.writes = make(map[mutation]ir.SourceLocation)
	r.lastWrite = make(map[mutation]ir.SourceLocation)
	r.local = make(map[mutation]bool)
	r.activeWrites = make(map[operand]bool)
	g := r.graph
	classWrites := map[string]map[classWrite]bool{}
	redirected, err := r.redirectStores(paths)
	if err != nil {
		return err
	}
	// Index calls in every document before following a returned alias.
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for site, store := range f.Values.MemberWrites {
			if err := r.ctx.Err(); err != nil {
				return err
			}
			if err := g.ChargeFlow(1); err != nil {
				return err
			}
			if redirected[ir.SourceLocation{Path: path, Span: site}] {
				continue
			}
			expr := f.Values.Values[site]
			if write, ok := r.classWrite(path, store, expr); ok {
				if classWrites[expr.Name] == nil {
					classWrites[expr.Name] = map[classWrite]bool{}
				}
				classWrites[expr.Name][write] = true
			}
			if root := f.Values.MemberRoots[site]; root.End != 0 {
				at := ir.SourceLocation{Path: path, Span: root}
				r.local[mutation{at, expr.Name}] = true
				// A write through a formal can affect the caller's object.
				// Only the callee has a CFG ordering for the store.
				incoming, err := r.parameter(operand{SourceLocation: at}, true)
				if err != nil {
					return err
				}
				for _, arg := range incoming.Inputs {
					if err := r.invalidate(arg, expr.Name); err != nil {
						return err
					}
				}
			} else {
				q := operand{SourceLocation: ir.SourceLocation{Path: path, Span: expr.Input}}
				if f.Values.Evaluations[site].Ordinal != 0 {
					q.effectAt = ir.SourceLocation{Path: path, Span: site}
				}
				// +spec=An unordered write through an alias also affects the
				// object it denotes, even when no initializer supplies its value.
				// +link=component://docs/compiler/analysis.md#属性中的函数值
				if origin := f.Values.Origins[expr.Input]; origin.Root.End != 0 && origin.Root != expr.Input {
					object := q
					object.Span = origin.Root
					if err := r.invalidate(object, expr.Name); err != nil {
						return err
					}
				}
				if err := r.invalidate(q, expr.Name); err != nil {
					return err
				}
			}
		}
	}
	return r.indexClassChanges(classWrites)
}

func (r *Resolver) canRead(q operand) bool {
	if q.End == 0 {
		return false
	}
	if key := q.path; key != nil {
		// A read from a different body has no ordering against local stores.
		if r.Mutated(q.SourceLocation, key.name, key.read) || r.local[mutation{q.SourceLocation, key.name}] && key.initial != q.SourceLocation {
			return false
		}
	}
	return true
}

// A forwarding cycle can grow a selector path indefinitely.
func cycleKey(q operand) operand {
	q.path = nil
	return q
}

func (r *Resolver) read(q operand) (callbackSource, error) {
	g := r.graph
	v := g.Scope.Files[q.Path].Values
	if v == nil {
		return callbackSource{}, nil
	}
	expr := v.Values[q.Span]
	switch expr.Op {
	case ir.FunctionType:
		if i, ok := v.FunctionLiterals[expr.Input]; ok && q.path == nil {
			return callbackSource{Kind: ir.CallbackBinding, Target: ir.DeclarationRef(q.Path, i), At: q.SourceLocation}, nil
		}
	case ir.ValueName, ir.MemberValue:
		_, store := v.MemberWrites[q.Span]
		if expr.Op == ir.MemberValue && r.receiverChanged(q.Path, q.Span) {
			if store && !r.rebound(q.Path, q.Span) || !store && r.Replaced(q.SourceLocation, expr) {
				return callbackSource{}, nil
			}
			// Revisit the actual receiver instead of its original allocation.
			break
		}
		binding := g.Resolution.Names[q.SourceLocation]
		if binding.ValueSite.Path == q.Path && v.CapturedWrites[binding.ValueSite.Span] {
			return callbackSource{}, nil
		}
		if q.path == nil && len(binding.Targets) == 1 && binding.Targets[0].IsDeclaration() {
			t := binding.Targets[0].Ref
			d := g.Scope.Files[t.Path].Declarations[t.Declaration]
			if d.Kind == "function" && d.SignatureSpan.End != 0 || d.Callable && d.ImmutableBinding {
				return callbackSource{Kind: ir.CallbackBinding, Target: t, At: q.SourceLocation}, nil
			}
		}
		if expr.Op == ir.MemberValue && !store {
			if !q.initial && q.path == nil && q.frame == nil {
				if src := r.assignedByCall(q.SourceLocation, expr); src.End != 0 {
					return callbackSource{Kind: ir.CallbackForward, Next: operand{SourceLocation: src}}, nil
				}
			}
			if expr.Name == "" || r.Replaced(q.SourceLocation, expr) || r.staleResult(q.Path, expr) {
				return callbackSource{}, nil
			}
			if q.path == nil {
				sel := g.Selections[ir.SourceLocation{Path: q.Path, Span: expr.Selector}]
				if len(sel.Members) == 1 {
					target := sel.Members[0].Ref
					d := g.Scope.Files[target.Path].Declarations[target.Declaration]
					if d.Accessor != "" {
						return callbackSource{}, nil
					}
					if g.Resolution.Inputs.Modules.Objects[q.Path].Order[v.MemberRoots[q.Span]] == nil && (q.initial || len(r.Definitions(q.SourceLocation).Sites) == 0) {
						if d.Kind == "method" {
							return callbackSource{Kind: ir.CallbackBinding, Target: target, At: q.SourceLocation}, nil
						}
						if d.Kind == "field" {
							field := g.Scope.Files[target.Path].Values
							if field != nil {
								at := ir.SourceLocation{Path: target.Path, Span: field.WriteSources[d.NameSpan]}
								return callbackSource{Kind: ir.CallbackForward, Next: operand{SourceLocation: at}}, nil
							}
						}
					}
				}
			}
		}
	}
	return r.sources(q, false)
}

// +spec=An observed member write invalidates every possible source.
// Reads instead require a complete join. Both traverse the same aliases,
// including the application that produced a returned object.
// +link=component://docs/compiler/analysis.md#跨函数值流
func (r *Resolver) invalidate(q operand, key string) error {
	guard := cycleKey(q)
	if q.End == 0 || r.activeWrites[guard] {
		return nil
	}
	r.activeWrites[guard] = true
	defer delete(r.activeWrites, guard)
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if err := r.graph.ChargeFlow(1); err != nil {
		return err
	}
	if q.path == nil && q.frame == nil {
		effect := mutation{q.SourceLocation, key}
		first, seen := r.writes[effect]
		last := r.lastWrite[effect]
		if !seen {
			r.writes[effect], r.lastWrite[effect] = q.effectAt, q.effectAt
		} else {
			// The earliest effect can invalidate a snapshot. A definite
			// replacement must also come after every possible mutation.
			if first != q.effectAt && !r.before(first, q.effectAt) {
				if r.before(q.effectAt, first) {
					r.writes[effect] = q.effectAt
				} else {
					r.writes[effect] = ir.SourceLocation{}
				}
			}
			if last != q.effectAt && !r.before(q.effectAt, last) {
				if r.before(last, q.effectAt) {
					r.lastWrite[effect] = q.effectAt
				} else {
					r.lastWrite[effect] = ir.SourceLocation{}
				}
			}
			if !q.initial && r.writes[effect] == first && r.lastWrite[effect] == last {
				return nil
			}
		}
	}
	sources, err := r.sources(q, true)
	if err != nil {
		return err
	}
	for _, input := range sources.Inputs {
		if err := r.invalidate(input, key); err != nil {
			return err
		}
	}
	return nil
}

// A read can survive only when it precedes every possible effect. The
// syntax adapter supplies order within a body, never across callbacks.
func (r *Resolver) before(read, write ir.SourceLocation) bool {
	if read.Path != write.Path || read.End == 0 || write.End == 0 {
		return false
	}
	order := r.graph.Scope.Files[read.Path].Values.Evaluations
	a, b := order[read.Span], order[write.Span]
	return a.Ordinal > 0 && a.Body == b.Body && a.Ordinal < b.Ordinal
}

func (r *Resolver) Mutated(at ir.SourceLocation, key string, read ir.SourceLocation) bool {
	for _, name := range []string{key, ""} {
		if write, ok := r.writes[mutation{at, name}]; ok && !r.before(read, write) {
			return true
		}
	}
	return false
}

func (r *Resolver) Replaced(q ir.SourceLocation, expr ir.ValueExpr) bool {
	if r.classChanges[ir.SourceLocation{Path: q.Path, Span: expr.Selector}] {
		return true
	}
	v := r.graph.Scope.Files[q.Path].Values
	root := ir.SourceLocation{Path: q.Path, Span: v.MemberRoots[q.Span]}
	base := ir.SourceLocation{Path: q.Path, Span: expr.Input}
	if r.local[mutation{root, expr.Name}] && len(r.Definitions(q).Sites) == 0 {
		return true
	}
	decl := r.graph.Resolution.Names[base].ValueSite
	if !r.Mutated(root, expr.Name, q) && !r.Mutated(base, expr.Name, q) && !r.Mutated(decl, expr.Name, q) {
		return false
	}
	// An unknown property store precedes a definite replacement only
	// when all aliases have ordered effects and this exact slot reaches
	// the read. An unordered closure or a later wildcard remains a veto.
	defs := r.Definitions(q)
	if root.End == 0 || v.Values[root.Span].Op != ir.ObjectValue || defs.MayBeUnbound || len(defs.Sites) != 1 {
		return true
	}
	store := ir.SourceLocation{Path: q.Path, Span: defs.Sites[0]}
	if v.MemberRoots[store.Span] != root.Span || v.Values[store.Span].Name != expr.Name ||
		!v.Evaluations[store.Span].Direct || !r.before(store, q) {
		return true
	}
	for _, target := range []ir.SourceLocation{root, base, decl} {
		for _, name := range []string{expr.Name, ""} {
			if effect, ok := r.lastWrite[mutation{target, name}]; ok && !r.before(effect, store) {
				return true
			}
		}
	}
	return false
}

func (r *Resolver) sources(q operand, effect bool) (callbackSource, error) {
	g := r.graph
	v := g.Scope.Files[q.Path].Values
	var src callbackSource
	if v == nil {
		return src, nil
	}
	expr := v.Values[q.Span]
	_, store := v.MemberWrites[q.Span]
	switch {
	case expr.Op == ir.MemberValue && !store:
		if !q.initial && (effect || !r.receiverChanged(q.Path, q.Span) || r.rebound(q.Path, q.Span)) {
			defs := r.Definitions(q.SourceLocation)
			if len(defs.Sites) != 0 {
				src, err := r.alternatives(q, defs.Sites)
				for i, input := range src.Inputs {
					if input.Span == v.MemberRoots[q.Span] {
						src.Inputs[i] = q
						src.Inputs[i].initial = true
					}
				}
				if !effect && defs.MayBeUnbound {
					return callbackSource{}, err
				}
				return src, err
			}
		}
		s := selector{read: q.SourceLocation, name: expr.Name, next: q.path}
		if q.initial {
			s.initial = ir.SourceLocation{Path: q.Path, Span: v.MemberRoots[q.Span]}
		}
		if r.paths[s] == nil {
			r.paths[s] = &s
		}
		q.path, q.Span, q.initial = r.paths[s], expr.Input, false
	case expr.Op == ir.ObjectValue:
		if q.path == nil {
			return src, nil
		}
		fields := v.Literals[q.Span].Fields
		if effect && q.path.name == "" {
			// A computed receiver may denote any explicitly stored object.
			if err := g.ChargeFlow(len(fields)); err != nil {
				return src, err
			}
			q.path = q.path.next
			src.Kind = ir.CallbackAlternatives
			for _, field := range fields {
				q.Span = field.Value
				src.Inputs = append(src.Inputs, q)
			}
			return src, nil
		}
		if g.Resolution.Inputs.Modules.Objects[q.Path].Order[q.Span] != nil {
			values, err := r.copyFor(q).copiedField(q.Path, q.Span, q.path.name, Span{}, map[Span]bool{})
			if err != nil || !effect && (values.Unknown || values.Absent) {
				return callbackSource{}, err
			}
			q.path = q.path.next
			return r.alternatives(q, values.Sites)
		}
		q.Span, q.path = fields[q.path.name].Value, q.path.next
	case len(v.Alternatives[q.Span]) != 0:
		return r.alternatives(q, v.Alternatives[q.Span])
	case expr.Op == ir.CallResult:
		return r.returned(q, effect)
	case expr.Op == ir.AliasValue:
		q.Span = expr.Input
	case v.WriteSources[q.Span].End != 0:
		q.Span = v.WriteSources[q.Span]
	case expr.Op == ir.ValueName:
		defs := g.Index.Reaching[q.Path].Uses[q.Span]
		if (!defs.MayBeUnbound || effect) && len(defs.Sites) > 0 {
			return r.alternatives(q, defs.Sites)
		}
		binding := g.Resolution.Names[q.SourceLocation]
		if effect && binding.ValueSite.End != 0 {
			q.SourceLocation, q.frame = binding.ValueSite, nil
			return callbackSource{Kind: ir.CallbackAlternatives, Inputs: []operand{q}}, nil
		}
		if binding.ValueSite.End == 0 || len(binding.Targets) != 1 || !binding.Targets[0].IsDeclaration() {
			return src, nil
		}
		target := binding.Targets[0]
		if !g.Scope.Files[target.Path].Declarations[target.Declaration].ImmutableBinding {
			return src, nil
		}
		// A captured or imported constant belongs to its defining environment.
		q.SourceLocation, q.frame = binding.ValueSite, nil
	default:
		return r.parameter(q, effect)
	}
	src.Kind, src.Inputs = ir.CallbackAlternatives, []operand{q}
	return src, nil
}

func (r *Resolver) alternatives(q operand, sites []Span) (callbackSource, error) {
	if err := r.graph.ChargeFlow(len(sites)); err != nil {
		return callbackSource{}, err
	}
	src := callbackSource{Kind: ir.CallbackAlternatives, Inputs: make([]operand, len(sites))}
	for i, site := range sites {
		q.Span = site
		src.Inputs[i] = q
	}
	return src, nil
}

// A supplied argument can be mutated even if an optional trailing
// argument is absent. Positive invocation proofs still require fixed arity.
func (r *Resolver) argument(arg ir.ArgumentBinding, effect bool) ir.SourceLocation {
	if effect {
		v := r.graph.Scope.Files[arg.Site.Path].Values
		args := v.Arguments[arg.Site.Span]
		if prefix, ok := v.SpreadPrefixes[arg.Site.Span]; ok {
			args = prefix
		}
		if arg.Slot < len(args) {
			return ir.SourceLocation{Path: arg.Site.Path, Span: args[arg.Slot]}
		}
	}
	return arg.Operand(r.graph)
}

// +spec=Substitute only arguments from the application that produced
// this result. Reading a formal restores the caller's environment.
func (r *Resolver) parameter(q operand, effect bool) (callbackSource, error) {
	g := r.graph
	var src callbackSource
	if a := q.frame; a != nil {
		if q.Path != a.target.Path {
			return src, nil
		}
		f := g.Scope.Files[q.Path]
		params := f.Values.ParameterSites[f.Declarations[a.target.Declaration].NameSpan]
		if err := g.ChargeFlow(len(params)); err != nil {
			return src, err
		}
		if slot := slices.Index(params, q.Span); slot >= 0 {
			arg := ir.ArgumentBinding{Site: a.site, Callee: a.target, Slot: slot}
			q.SourceLocation, q.frame = r.argument(arg, effect), a.parent
			src.Kind, src.Inputs = ir.CallbackAlternatives, []operand{q}
		}
		return src, nil
	}
	inputs := r.inputs.Lookup(q.SourceLocation)
	if err := g.ChargeFlow(inputs.Len()); err != nil {
		return src, err
	}
	if !effect {
		return callbackSource{Kind: ir.CallbackArguments, Arguments: inputs}, nil
	}
	src.Kind = ir.CallbackAlternatives
	for i := range inputs.Len() {
		arg := inputs.At(i)
		q.effectAt = arg.Site
		q.SourceLocation = r.argument(arg, true)
		src.Inputs = append(src.Inputs, q)
	}
	return src, nil
}

// +spec=Only complete synchronous returns can establish a callable.
// Recursive applications cannot prove themselves.
// +link=component://docs/compiler/analysis.md#返回值来源
func (r *Resolver) returned(q operand, effect bool) (callbackSource, error) {
	ref, ok := r.calls[q.SourceLocation]
	if !ok {
		return callbackSource{}, nil
	}
	f := r.graph.Scope.Files[ref.Path]
	name := f.Declarations[ref.Declaration].NameSpan
	if !effect {
		v := r.graph.Scope.Files[q.Path].Values
		if _, spread := v.SpreadPrefixes[q.Span]; spread || f.Values == nil || len(v.Arguments[q.Span]) != len(f.Values.ParameterSites[name]) {
			return callbackSource{}, nil
		}
	}
	summary := r.graph.Index.Nodes[ref].Summary
	returns := summary.SynchronousReturns()
	// Possible writes matter even if another path omits the value.
	if effect && summary.Coverage() == ir.PartialReturns && !summary.Async {
		returns = summary.Returns
	}
	if len(returns) == 0 {
		return callbackSource{}, nil
	}
	for a := q.frame; a != nil; a = a.parent {
		if err := r.graph.ChargeFlow(1); err != nil {
			return callbackSource{}, err
		}
		if a.site == q.SourceLocation {
			return callbackSource{}, nil
		}
	}
	frame := &application{q.SourceLocation, ref, q.frame}
	src, err := r.alternatives(operand{SourceLocation: ir.SourceLocation{Path: ref.Path}, path: q.path, frame: frame, effectAt: q.effectAt}, returns)
	src.Kind, src.At = ir.CallbackResult, q.SourceLocation
	return src, err
}
