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
	key   string
	frame *application
}

type candidate struct {
	target ir.Ref
	source ir.SourceLocation
	basis  string
}

type resolver struct {
	ctx    context.Context
	graph  *ir.Graph
	calls  map[ir.SourceLocation]ir.Ref
	cache  map[operand][]candidate
	writes map[operand]bool
}

// +spec=Only direct, unambiguous calls supply factory bodies. Dispatch
// candidates from one query must never become another query's inputs.
// +link=component://docs/analysis.md#跨函数值流
func dispatch(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	r := resolver{
		ctx: ctx, graph: g, calls: map[ir.SourceLocation]ir.Ref{},
		cache: map[operand][]candidate{}, writes: map[operand]bool{},
	}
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
	// Index calls in every document before following a returned alias.
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for site, keys := range f.Values.MutatedMembers {
			for key := range keys {
				if err := r.invalidate(operand{SourceLocation: ir.SourceLocation{Path: path, Span: site}, key: key}); err != nil {
					return err
				}
			}
		}
	}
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
			if call.Receiver != "" && call.Imported {
				// Namespace and imported receiver calls require the module
				// binder's own target proof, including ambiguity checks.
				continue
			}
			q := operand{SourceLocation: ir.SourceLocation{Path: path, Span: expr.Input}}
			candidates, err := r.resolve(q)
			if err != nil {
				return err
			}
			if len(candidates) == 0 {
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

func (r *resolver) resolve(q operand) ([]candidate, error) {
	if q.End == 0 || r.mutated(q.SourceLocation, q.key) {
		return nil, nil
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
	r.cache[q] = nil // A forwarding cycle cannot prove a complete join.
	result, err := r.trace(q)
	r.cache[q] = result
	return result, err
}

func (r *resolver) trace(q operand) ([]candidate, error) {
	g := r.graph
	v := g.Scope.Files[q.Path].Values
	if v == nil {
		return nil, nil
	}
	expr := v.Values[q.Span]
	switch expr.Op {
	case ir.ObjectValue:
		if q.key == "" {
			return nil, nil
		}
		q.Span, q.key = v.Literals[q.Span].Fields[q.key].Value, ""
		return r.resolve(q)
	case ir.FunctionType:
		if i, ok := v.FunctionLiterals[expr.Input]; ok && q.key == "" {
			return []candidate{{ir.DeclarationRef(q.Path, i), q.SourceLocation, "callable_binding"}}, nil
		}
	case ir.ValueName, ir.MemberValue:
		binding := g.Names[q.SourceLocation]
		if q.key == "" && len(binding.Targets) == 1 && binding.Targets[0].IsDeclaration() {
			t := binding.Targets[0].Ref
			d := g.Scope.Files[t.Path].Declarations[t.Declaration]
			if d.Kind == "function" && d.SignatureSpan.End != 0 || d.Callable && d.ImmutableBinding {
				return []candidate{{t, q.SourceLocation, "callable_binding"}}, nil
			}
		}
		if expr.Op == ir.MemberValue {
			if q.key != "" {
				return nil, nil
			}
			base := ir.SourceLocation{Path: q.Path, Span: expr.Input}
			if r.mutated(g.Names[base].ValueSite, expr.Name) {
				return nil, nil
			}
			sel := g.Selections[ir.SourceLocation{Path: q.Path, Span: expr.Selector}]
			if len(sel.Members) == 1 {
				target := sel.Members[0].Ref
				d := g.Scope.Files[target.Path].Declarations[target.Declaration]
				if d.Kind == "method" && d.Accessor == "" {
					return []candidate{{target, q.SourceLocation, "callable_binding"}}, nil
				}
				if d.Kind == "field" {
					field := g.Scope.Files[target.Path].Values
					if field != nil {
						return r.resolve(operand{SourceLocation: ir.SourceLocation{Path: target.Path, Span: field.WriteSources[d.NameSpan]}})
					}
				}
			}
			q.SourceLocation, q.key = base, expr.Name
			return r.resolve(q)
		}
		if r.mutated(binding.ValueSite, q.key) {
			return nil, nil
		}
	}
	sources, err := r.sources(q)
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
func (r *resolver) invalidate(q operand) error {
	if q.End == 0 {
		return nil
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if err := r.graph.ChargeFlow(1); err != nil {
		return err
	}
	if r.writes[q] {
		return nil
	}
	r.writes[q] = true
	sources, err := r.sources(q)
	if err != nil {
		return err
	}
	for _, input := range sources.inputs {
		if err := r.invalidate(input); err != nil {
			return err
		}
	}
	return nil
}

func (r *resolver) mutated(at ir.SourceLocation, key string) bool {
	return key != "" && (r.writes[operand{SourceLocation: at, key: key}] || r.writes[operand{SourceLocation: at}])
}

type provenance struct {
	inputs     []operand
	basis      string
	incomplete bool
}

func (r *resolver) sources(q operand) (provenance, error) {
	g := r.graph
	v := g.Scope.Files[q.Path].Values
	var src provenance
	if v == nil {
		return src, nil
	}
	expr := v.Values[q.Span]
	switch {
	case len(v.Alternatives[q.Span]) != 0:
		return r.alternatives(q, v.Alternatives[q.Span])
	case expr.Op == ir.CallResult:
		return r.returned(q)
	case expr.Op == ir.AliasValue:
		q.Span = expr.Input
	case v.WriteSources[q.Span].End != 0:
		q.Span = v.WriteSources[q.Span]
	case expr.Op == ir.ValueName:
		defs := g.Index.Reaching[q.Path].Uses[q.Span]
		if !defs.MayBeUnbound && len(defs.Sites) > 0 {
			return r.alternatives(q, defs.Sites)
		}
		binding := g.Names[q.SourceLocation]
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
		return r.parameter(q)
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

// +spec=Substitute only arguments from the application that produced
// this result. Reading a formal restores the caller's environment.
func (r *resolver) parameter(q operand) (provenance, error) {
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
			q.SourceLocation, q.frame = arg.Operand(g), a.parent
			src.inputs = []operand{q}
		}
		return src, nil
	}
	inputs := g.ParameterInputs[q.SourceLocation]
	if err := g.ChargeFlow(len(inputs)); err != nil {
		return src, err
	}
	src.basis = "callable_argument"
	for _, arg := range inputs {
		q.SourceLocation = arg.Operand(g)
		src.inputs = append(src.inputs, q)
	}
	return src, nil
}

// +spec=Only complete synchronous returns can establish a callable.
// Recursive applications cannot prove themselves.
// +link=component://docs/analysis.md#返回值来源
func (r *resolver) returned(q operand) (provenance, error) {
	ref, ok := r.calls[q.SourceLocation]
	if !ok {
		return provenance{}, nil
	}
	f := r.graph.Scope.Files[ref.Path]
	name := f.Declarations[ref.Declaration].NameSpan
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
	src, err := r.alternatives(operand{SourceLocation: ir.SourceLocation{Path: ref.Path}, key: q.key, frame: frame}, summary.Returns)
	src.basis, src.incomplete = "callable_result", summary.MayOmitValue
	return src, err
}
