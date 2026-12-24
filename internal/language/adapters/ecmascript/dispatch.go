package ecmascript

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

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

type candidate struct {
	target ir.Ref
	source ir.SourceLocation
	basis  string
}

type resolver struct {
	ctx          context.Context
	graph        *ir.Graph
	calls        map[ir.SourceLocation]ir.Ref
	inputs       map[ir.SourceLocation][]ir.ArgumentBinding
	cache        map[operand][]candidate
	writes       map[mutation]ir.SourceLocation
	lastWrite    map[mutation]ir.SourceLocation
	local        map[mutation]bool
	classChanges map[ir.SourceLocation]bool
	changes      map[ir.SourceLocation]bool
	prior        map[ir.SourceLocation]ir.DefinitionSet
	active       map[operand]bool
	paths        map[selector]*selector
}

// +spec=Only direct, unambiguous calls supply factory bodies. Dispatch
// candidates from one query must never become another query's inputs.
// +link=component://docs/analysis.md#跨函数值流
func dispatch(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	r := newResolver(ctx, g)
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(site.Targets) == 1 && site.Targets[0].Confidence != ir.Speculative && site.Targets[0].Target.IsDeclaration() {
				r.calls[ir.SourceLocation{Path: path, Span: call.Span}] = site.Targets[0].Target
			}
		}
	}
	if err := r.indexWrites(paths); err != nil {
		return err
	}
	return r.bindValues(paths, limit, false)
}

// +spec=Direct copies and stored implementations bind during calls.
// An actual argument or factory result needs the later application index.
// +link=component://docs/analysis.md#函数值绑定
func (r *resolver) bindValues(paths []string, limit int, direct bool) error {
	ctx, g := r.ctx, r.graph
	for _, path := range paths {
		f := g.Scope.Files[path]
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if site.Gap == "" || f.Values == nil {
				continue
			}
			expr := f.Values.Values[call.Span]
			if expr.Op != ir.CallResult {
				continue
			}
			q := operand{SourceLocation: ir.SourceLocation{Path: path, Span: expr.Input}}
			if call.Receiver != "" && call.Imported && !g.MemberCallee(path, call).Known {
				// Only a uniquely bound immutable export supplies an initializer.
				decl := g.Names[q.SourceLocation].ValueSite
				if decl.End == 0 || decl.Path == path {
					continue
				}
				q.SourceLocation = decl
			}
			candidates, err := r.resolve(q)
			if err != nil {
				return err
			}
			if len(candidates) == 0 || direct && slices.ContainsFunc(candidates, func(c candidate) bool { return c.basis != "callable_binding" }) {
				continue
			}
			seen := map[candidate]bool{}
			for _, c := range candidates {
				if seen[c] {
					continue
				}
				seen[c] = true
				confidence := ir.Constrained
				if c.basis != "callable_binding" {
					confidence = ir.Speculative
				}
				if call.Receiver != "" && len(candidates) == 1 && c.target.IsDeclaration() {
					owner := g.Scope.Files[c.target.Path].Declarations[c.target.Declaration]
					if owner.Kind == "property" && owner.Callable && owner.Name == call.Name {
						if err := g.BindCallee(site, ir.BindingTarget{Ref: c.target, Confidence: confidence}, limit); err != nil {
							return err
						}
					}
				}
				if err := g.BindCall(site, limit, ir.UseBinding{Target: c.target, Basis: c.basis, Location: &c.source, Confidence: confidence}); err != nil {
					return err
				}
			}
			site.Gap = ""
		}
	}
	return ctx.Err()
}

func newResolver(ctx context.Context, g *ir.Graph) *resolver {
	return &resolver{
		ctx: ctx, graph: g, inputs: g.ParameterInputs, calls: map[ir.SourceLocation]ir.Ref{},
		cache: map[operand][]candidate{}, writes: map[mutation]ir.SourceLocation{}, lastWrite: map[mutation]ir.SourceLocation{}, local: map[mutation]bool{}, changes: map[ir.SourceLocation]bool{},
		active: map[operand]bool{}, paths: map[selector]*selector{},
	}
}

func (r *resolver) indexWrites(paths []string) error {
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
				for _, arg := range incoming.inputs {
					if err := r.invalidate(arg, expr.Name); err != nil {
						return err
					}
				}
			} else {
				q := operand{SourceLocation: ir.SourceLocation{Path: path, Span: expr.Input}}
				if f.Values.Evaluations[site].Ordinal != 0 {
					q.effectAt = ir.SourceLocation{Path: path, Span: site}
				}
				if err := r.invalidate(q, expr.Name); err != nil {
					return err
				}
			}
		}
	}
	return r.indexClassChanges(classWrites)
}

func (r *resolver) resolve(q operand) ([]candidate, error) {
	if q.End == 0 {
		return nil, nil
	}
	if key := q.path; key != nil {
		// A read from a different body has no ordering against local stores.
		if r.mutated(q.SourceLocation, key.name, key.read) || r.local[mutation{q.SourceLocation, key.name}] && key.initial != q.SourceLocation {
			return nil, nil
		}
	}
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	if err := r.graph.ChargeFlow(1); err != nil {
		return nil, err
	}
	if result, ok := r.cache[q]; ok {
		return result, nil
	}
	if !r.enter(q) {
		return nil, nil
	}
	defer r.leave(q)
	r.cache[q] = nil
	result, err := r.trace(q)
	r.cache[q] = result
	return result, err
}

// A forwarding cycle can grow a selector path indefinitely. The cache
// distinguishes paths, while active entries guard the source and frame.
func (r *resolver) enter(q operand) bool {
	q.path = nil
	if r.active[q] {
		return false
	}
	r.active[q] = true
	return true
}

func (r *resolver) leave(q operand) {
	q.path = nil
	delete(r.active, q)
}

func (r *resolver) trace(q operand) ([]candidate, error) {
	g := r.graph
	v := g.Scope.Files[q.Path].Values
	if v == nil {
		return nil, nil
	}
	expr := v.Values[q.Span]
	switch expr.Op {
	case ir.FunctionType:
		if i, ok := v.FunctionLiterals[expr.Input]; ok && q.path == nil {
			return []candidate{{ir.DeclarationRef(q.Path, i), q.SourceLocation, "callable_binding"}}, nil
		}
	case ir.ValueName, ir.MemberValue:
		_, store := v.MemberWrites[q.Span]
		if expr.Op == ir.MemberValue && r.receiverChanged(q.Path, q.Span) {
			if store && !r.rebound(q.Path, q.Span) || !store && r.replaced(q, expr) {
				return nil, nil
			}
			// Revisit the actual receiver instead of its original allocation.
			break
		}
		binding := g.Names[q.SourceLocation]
		if binding.ValueSite.Path == q.Path && v.CapturedWrites[binding.ValueSite.Span] {
			return nil, nil
		}
		if q.path == nil && len(binding.Targets) == 1 && binding.Targets[0].IsDeclaration() {
			t := binding.Targets[0].Ref
			d := g.Scope.Files[t.Path].Declarations[t.Declaration]
			if d.Kind == "function" && d.SignatureSpan.End != 0 || d.Callable && d.ImmutableBinding {
				return []candidate{{t, q.SourceLocation, "callable_binding"}}, nil
			}
		}
		if expr.Op == ir.MemberValue && !store {
			if !q.initial && q.path == nil && q.frame == nil {
				if src := r.assignedByCall(q.SourceLocation, expr); src.End != 0 {
					return r.resolve(operand{SourceLocation: src})
				}
			}
			if expr.Name == "" || r.replaced(q, expr) || r.staleResult(q.Path, expr) {
				return nil, nil
			}
			if q.path == nil {
				sel := g.Selections[ir.SourceLocation{Path: q.Path, Span: expr.Selector}]
				if len(sel.Members) == 1 {
					target := sel.Members[0].Ref
					d := g.Scope.Files[target.Path].Declarations[target.Declaration]
					if d.Accessor != "" {
						return nil, nil
					}
					if v.Literals[v.MemberRoots[q.Span]].Shape == nil && (q.initial || len(r.definitions(q.SourceLocation).Sites) == 0) {
						if d.Kind == "method" {
							return []candidate{{target, q.SourceLocation, "callable_binding"}}, nil
						}
						if d.Kind == "field" {
							field := g.Scope.Files[target.Path].Values
							if field != nil {
								return r.resolve(operand{SourceLocation: ir.SourceLocation{Path: target.Path, Span: field.WriteSources[d.NameSpan]}})
							}
						}
					}
				}
			}
		}
	}
	sources, err := r.sources(q, false)
	if err != nil || sources.incomplete {
		return nil, err
	}
	var out []candidate
	for _, input := range sources.inputs {
		part, err := r.resolve(input)
		if err != nil || len(part) == 0 {
			return nil, err
		}
		if err := g.ChargeFlow(len(part)); err != nil {
			return nil, err
		}
		for _, c := range part {
			// Copies keep the supplying argument. A factory result has
			// its own source location, even across a forwarding call.
			if sources.basis == "callable_argument" && c.basis == "callable_binding" {
				c.basis, c.source = sources.basis, input.SourceLocation
			} else if sources.basis == "callable_result" {
				c.basis, c.source = sources.basis, q.SourceLocation
			}
			out = append(out, c)
		}
	}
	return out, nil
}

// +spec=An observed member write invalidates every possible source.
// Reads instead require a complete join. Both traverse the same aliases,
// including the application that produced a returned object.
// +link=component://docs/analysis.md#跨函数值流
func (r *resolver) invalidate(q operand, key string) error {
	if q.End == 0 || !r.enter(q) {
		return nil
	}
	defer r.leave(q)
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
	for _, input := range sources.inputs {
		if err := r.invalidate(input, key); err != nil {
			return err
		}
	}
	return nil
}

// A read can survive only when it precedes every possible effect. The
// syntax adapter supplies order within a body, never across callbacks.
func (r *resolver) before(read, write ir.SourceLocation) bool {
	if read.Path != write.Path || read.End == 0 || write.End == 0 {
		return false
	}
	order := r.graph.Scope.Files[read.Path].Values.Evaluations
	a, b := order[read.Span], order[write.Span]
	return a.Ordinal > 0 && a.Body == b.Body && a.Ordinal < b.Ordinal
}

func (r *resolver) mutated(at ir.SourceLocation, key string, read ir.SourceLocation) bool {
	for _, name := range []string{key, ""} {
		if write, ok := r.writes[mutation{at, name}]; ok && !r.before(read, write) {
			return true
		}
	}
	return false
}

func (r *resolver) replaced(q operand, expr ir.ValueExpr) bool {
	if r.classChanges[ir.SourceLocation{Path: q.Path, Span: expr.Selector}] {
		return true
	}
	v := r.graph.Scope.Files[q.Path].Values
	root := ir.SourceLocation{Path: q.Path, Span: v.MemberRoots[q.Span]}
	base := ir.SourceLocation{Path: q.Path, Span: expr.Input}
	if r.local[mutation{root, expr.Name}] && len(r.definitions(q.SourceLocation).Sites) == 0 {
		return true
	}
	decl := r.graph.Names[base].ValueSite
	if !r.mutated(root, expr.Name, q.SourceLocation) && !r.mutated(base, expr.Name, q.SourceLocation) && !r.mutated(decl, expr.Name, q.SourceLocation) {
		return false
	}
	// An unknown property store precedes a definite replacement only
	// when all aliases have ordered effects and this exact slot reaches
	// the read. An unordered closure or a later wildcard remains a veto.
	defs := r.definitions(q.SourceLocation)
	if root.End == 0 || v.Values[root.Span].Op != ir.ObjectValue || defs.MayBeUnbound || len(defs.Sites) != 1 {
		return true
	}
	store := ir.SourceLocation{Path: q.Path, Span: defs.Sites[0]}
	if v.MemberRoots[store.Span] != root.Span || v.Values[store.Span].Name != expr.Name ||
		!v.Evaluations[store.Span].Direct || !r.before(store, q.SourceLocation) {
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

type provenance struct {
	inputs     []operand
	basis      string
	incomplete bool
}

func (r *resolver) sources(q operand, effect bool) (provenance, error) {
	g := r.graph
	v := g.Scope.Files[q.Path].Values
	var src provenance
	if v == nil {
		return src, nil
	}
	expr := v.Values[q.Span]
	_, store := v.MemberWrites[q.Span]
	switch {
	case expr.Op == ir.MemberValue && !store:
		if !q.initial && (effect || !r.receiverChanged(q.Path, q.Span) || r.rebound(q.Path, q.Span)) {
			defs := r.definitions(q.SourceLocation)
			if len(defs.Sites) != 0 {
				src, err := r.alternatives(q, defs.Sites)
				for i, input := range src.inputs {
					if input.Span == v.MemberRoots[q.Span] {
						src.inputs[i] = q
						src.inputs[i].initial = true
					}
				}
				src.incomplete = defs.MayBeUnbound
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
			for _, field := range fields {
				q.Span = field.Value
				src.inputs = append(src.inputs, q)
			}
			return src, nil
		}
		if v.Literals[q.Span].Shape != nil {
			values, err := r.copyFor(q).copiedField(q.Path, q.Span, q.path.name, Span{}, map[Span]bool{})
			if err != nil || !effect && (values.unknown || values.absent) {
				return provenance{incomplete: true}, err
			}
			q.path = q.path.next
			return r.alternatives(q, values.sites)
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
		binding := g.Names[q.SourceLocation]
		if effect && binding.ValueSite.End != 0 {
			q.SourceLocation, q.frame = binding.ValueSite, nil
			return provenance{inputs: []operand{q}}, nil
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
	src.inputs = []operand{q}
	return src, nil
}

func (r *resolver) alternatives(q operand, sites []Span) (provenance, error) {
	if err := r.graph.ChargeFlow(len(sites)); err != nil {
		return provenance{}, err
	}
	src := provenance{inputs: make([]operand, len(sites))}
	for i, site := range sites {
		q.Span = site
		src.inputs[i] = q
	}
	return src, nil
}

// A supplied argument can be mutated even if an optional trailing
// argument is absent. Positive invocation proofs still require fixed arity.
func (r *resolver) argument(arg ir.ArgumentBinding, effect bool) ir.SourceLocation {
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
func (r *resolver) parameter(q operand, effect bool) (provenance, error) {
	g := r.graph
	var src provenance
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
			src.inputs = []operand{q}
		}
		return src, nil
	}
	inputs := r.inputs[q.SourceLocation]
	if err := g.ChargeFlow(len(inputs)); err != nil {
		return src, err
	}
	src.basis = "callable_argument"
	for _, arg := range inputs {
		if effect {
			q.effectAt = arg.Site
		}
		q.SourceLocation = r.argument(arg, effect)
		src.inputs = append(src.inputs, q)
	}
	return src, nil
}

// +spec=Only complete synchronous returns can establish a callable.
// Recursive applications cannot prove themselves.
// +link=component://docs/analysis.md#返回值来源
func (r *resolver) returned(q operand, effect bool) (provenance, error) {
	ref, ok := r.calls[q.SourceLocation]
	if !ok {
		return provenance{}, nil
	}
	f := r.graph.Scope.Files[ref.Path]
	name := f.Declarations[ref.Declaration].NameSpan
	if !effect {
		v := r.graph.Scope.Files[q.Path].Values
		if _, spread := v.SpreadPrefixes[q.Span]; spread || f.Values == nil || len(v.Arguments[q.Span]) != len(f.Values.ParameterSites[name]) {
			return provenance{}, nil
		}
	}
	summary := r.graph.Flow[ref.Path].Functions[name]
	if summary.Async || len(summary.Returns) == 0 {
		return provenance{}, nil
	}
	for a := q.frame; a != nil; a = a.parent {
		if err := r.graph.ChargeFlow(1); err != nil {
			return provenance{}, err
		}
		if a.site == q.SourceLocation {
			return provenance{}, nil
		}
	}
	frame := &application{q.SourceLocation, ref, q.frame}
	src, err := r.alternatives(operand{SourceLocation: ir.SourceLocation{Path: ref.Path}, path: q.path, frame: frame, effectAt: q.effectAt}, summary.Returns)
	src.basis, src.incomplete = "callable_result", summary.MayOmitValue
	return src, err
}
