package ecmascript

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/modulecall"
	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/resource"
)

// +spec=Use the checker at the original read unless runtime writes supply
// different operands. A present empty set vetoes the stale receiver.
// +link=component://docs/compiler/analysis.md#局部值流
func receiverProjections(ctx context.Context, g *ir.Graph, sites []pkg.MemberSite, limit int) (map[pkg.MemberSite][]tsprogram.Projection, error) {
	out := map[pkg.MemberSite][]tsprogram.Projection{}
	// Additional operands can revisit a path. Preserve query order and
	// release its analysis as soon as the final projection is detached.
	last := map[string]int{}
	for i, s := range sites {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		last[s.Path] = i
	}
	byPath := map[string]*receiverFlow{}
	defer func() {
		for _, p := range byPath {
			p.Release()
		}
	}()
	for i, s := range sites {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p := byPath[s.Path]
		if p == nil {
			v := g.Scope.Files[s.Path].Values
			if v == nil {
				continue
			}
			syntax, ok := v.Syntax.(*valueSyntax)
			if !ok {
				continue
			}
			p = &receiverFlow{ctx: ctx, receiverAnalysis: &receiverAnalysis{graph: g, path: s.Path, values: v, syntax: syntax, limit: limit}}
			byPath[s.Path] = p
		}
		if err := p.project(s, out); err != nil {
			return nil, err
		}
		if last[s.Path] == i {
			p.Release()
			delete(byPath, s.Path)
		}
	}
	return out, ctx.Err()
}

func (p *receiverFlow) project(s pkg.MemberSite, out map[pkg.MemberSite][]tsprogram.Projection) error {
	ctx, g, limit := p.ctx, p.graph, p.limit
	recv := Span{Start: s.ReceiverStartByte, End: s.ReceiverEndByte}
	if history := p.syntax.arrayReads[recv]; history != nil {
		items, err := p.arrayElements(recv, history)
		if err != nil {
			return err
		}
		out[s] = items
		return nil
	}
	p.use = recv
	expr := p.values.Values[recv]
	call := expr.Op == ir.CallResult
	if inputs := p.syntax.callbackInputs[recv]; len(inputs) > 0 {
		if call {
			known, stable := p.genericApplication(expr.Input)
			if !stable {
				if known {
					out[s] = nil
				}
				return nil
			}
		}
		if err := g.ChargeFlow(len(inputs)); err != nil {
			return err
		}
		for _, input := range inputs {
			out[s] = append(out[s], tsprogram.Projection{Operand: pkg.Location{Path: p.path, StartByte: input.site.Start, EndByte: input.site.End}, MapCallback: true, Spread: input.spread})
		}
		return nil
	}
	callback := false
	if call {
		recv = expr.Input
	} else if arg := p.mapCallback(expr); arg.End != 0 {
		recv, call, callback = arg, true, true
	}
	p.optional = p.syntax.optional[Span{Start: s.StartByte, End: s.EndByte}]
	if call && !callback && p.optional {
		branches, err := p.mapReceivers(p.use, recv, s.Name)
		if err != nil {
			return err
		}
		if len(branches) > 0 {
			if err := g.ChargeFlow(len(branches)); err != nil {
				return err
			}
			for _, at := range branches {
				out[s] = append(out[s], tsprogram.Projection{Operand: pkg.Location{Path: p.path, StartByte: at.Start, EndByte: at.End}, Property: "get", Call: true})
			}
			return nil
		}
	}
	result, err := p.read(recv, call)
	if err != nil {
		return err
	}
	if callback {
		if owner, ok := p.syntax.callbackBodies[recv]; ok {
			if err := ensureReaching(ctx, g, []string{p.path}, limit); err != nil {
				return err
			}
			var summary *ir.FunctionSummary
			if owner >= 0 {
				summary = g.Nodes[ir.DeclarationRef(p.path, owner)].Summary
			} else {
				summary = g.Preparation.InlineSummaries[ir.SourceLocation{Path: p.path, Span: recv}]
			}
			if exits := summary.SynchronousReturns(); len(exits) > 0 {
				call = false
				result = reachingOperands{changed: true, sites: exits}
			}
		}
	}
	if !result.changed && call && !callback {
		at := Span{Start: s.ReceiverStartByte, End: s.ReceiverEndByte}
		if method := p.values.Values[recv]; method.Op == ir.MemberValue && method.Name != "" && len(p.values.Arguments[at]) == 0 && len(p.values.MemberWrites) == 0 && len(p.syntax.calls) == 0 {
			base := p.graph.Resolution.Names.At(ir.SourceLocation{Path: p.path, Span: method.Input}).ValueSite
			if base.Path == p.path && p.values.Reassigned[base.Span] && !p.syntax.annotated[base.Span] {
				value, err := p.read(method.Input, false)
				if err != nil {
					return err
				}
				if value.changed {
					out[s] = nil
					if len(value.sites) == 1 {
						source := value.sites[0]
						out[s] = []tsprogram.Projection{{Operand: pkg.Location{Path: p.path, StartByte: source.Start, EndByte: source.End}, Property: method.Name, Call: true}}
					}
					return nil
				}
			}
		}
		if access, ok := p.syntax.arguments[at]; ok {
			values, changed, err := p.argumentValues(recv, access)
			if err != nil {
				return err
			}
			if changed {
				out[s] = values
				return nil
			}
		}
		exits, ok, err := p.factoryReturns(at, recv)
		if err != nil {
			return err
		}
		if ok {
			out[s] = exits
			return nil
		}
	}
	var fallback Span
	if !result.changed && !call && expr.Op == ir.MemberValue && expr.Name != "" {
		fallback, result, err = p.spreadFallback(p.values.MemberRoots[recv], expr.Name)
		if err != nil {
			return err
		}
	}
	if !result.changed {
		return nil
	}
	out[s] = nil
	if fallback.End != 0 && len(result.sites) > 0 {
		out[s] = append(out[s], tsprogram.Projection{Operand: pkg.Location{Path: p.path, StartByte: fallback.Start, EndByte: fallback.End}, Property: expr.Name})
	}
	if call && !callback {
		at := Span{Start: s.ReceiverStartByte, End: s.ReceiverEndByte}
		if _, spread := p.values.SpreadPrefixes[at]; spread || len(p.values.Arguments[at]) != 0 {
			// A copied generic may still have an instantiated checker
			// signature at the use. A replaced method cannot reuse it.
			if !p.reader().Changed(s.Path, recv) && len(result.sites) > 0 {
				delete(out, s)
			}
			return nil
		}
	}
	seen := map[Span]bool{}
	for _, at := range result.sites {
		if !seen[at] {
			seen[at] = true
			out[s] = append(out[s], tsprogram.Projection{Operand: pkg.Location{Path: s.Path, StartByte: at.Start, EndByte: at.End}, Call: call, MapCallback: callback, RequirePresent: result.requirePresent})
		}
	}
	return nil
}

// receiverFlow is a single execution over the document's analysis.
type receiverFlow struct {
	*receiverAnalysis
	ctx            context.Context
	resolver       *modulecall.Resolver
	writtenMembers map[string]bool
	use            Span
	active         map[Span]bool
	optional       bool
}

type receiverAnalysis struct {
	graph     *ir.Graph
	path      string
	values    *ir.ValueFlow
	syntax    *valueSyntax
	limit     int
	writes    *modulecall.WriteIndex
	setters   map[Span]Span
	uncertain map[ir.FlowVariable]bool
}

// +spec=Keep both operands of a conditional map even when structural
// inference collapses their value types. Only the SDK can establish
// whether get is a library lookup with a compatible key on every path.
// +link=component://docs/compiler/analysis.md#库签名实例化
func (p *receiverFlow) mapReceivers(call, fn Span, member string) ([]Span, error) {
	v := p.values
	method := v.Values[fn]
	if method.Op != ir.MemberValue || method.Name != "get" || v.Values[method.Input].Op != ir.ValueName || len(v.Arguments[call]) != 1 {
		return nil, nil
	}
	if _, spread := v.SpreadPrefixes[call]; spread || len(p.syntax.calls) != 0 {
		return nil, nil
	}
	base := p.graph.Resolution.Names.At(ir.SourceLocation{Path: p.path, Span: method.Input}).ValueSite
	if base.Path != p.path || v.Reassigned[base.Span] || p.syntax.annotated[base.Span] || v.Values[base.Span].Op != ir.AliasValue {
		return nil, nil
	}
	branches := v.Alternatives[v.WriteSources[base.Span]]
	if len(branches) == 0 {
		return nil, nil
	}
	// A dynamic write can replace either operation. A write to a
	// different static key cannot replace get or the selected member.
	if p.writtenMembers == nil && len(v.MemberWrites) > 0 {
		if err := p.graph.ChargeFlow(len(v.MemberWrites)); err != nil {
			return nil, err
		}
		p.writtenMembers = make(map[string]bool)
		for at := range v.MemberWrites {
			p.writtenMembers[v.Values[at].Name] = true
		}
	}
	if p.writtenMembers[""] || p.writtenMembers["get"] || p.writtenMembers[member] {
		return nil, nil
	}
	return branches, nil
}

// The indexed call supplies a query only. The SDK still has to establish
// numeric indexing, the library declaration and the callback signature.
func (p *receiverFlow) mapCallback(read ir.ValueExpr) Span {
	if read.Op != ir.MemberValue || read.Name != "" {
		return Span{}
	}
	call := p.values.Values[read.Input]
	if call.Op != ir.CallResult {
		return Span{}
	}
	fn := p.values.Values[call.Input]
	args := p.values.Arguments[read.Input]
	if fn.Op != ir.MemberValue || fn.Name != "map" || len(args) != 1 {
		return Span{}
	}
	if _, spread := p.values.SpreadPrefixes[read.Input]; spread {
		return Span{}
	}
	return args[0]
}

// +spec=The checker can include unreachable returns in an inferred
// signature. Use the shared CFG for nested exits and finally replacement.
// The provider also validates the corresponding SDK signature declaration.
// +link=component://docs/compiler/analysis.md#返回值来源
func (p *receiverFlow) factoryReturns(call, fn Span) ([]tsprogram.Projection, bool, error) {
	if _, spread := p.values.SpreadPrefixes[call]; spread || len(p.values.Arguments[call]) != 0 || p.values.Values[fn].Op != ir.ValueName {
		return nil, false, nil
	}
	targets := p.graph.Resolution.Names.At(ir.SourceLocation{Path: p.path, Span: fn}).Targets
	if len(targets) != 1 || targets[0].Confidence != ir.Exact || !targets[0].IsDeclaration() {
		return nil, false, nil
	}
	t := targets[0]
	f := p.graph.Scope.Files[t.Path]
	d := f.Declarations[t.Declaration]
	if d.Kind != "function" || f.Values == nil {
		return nil, false, nil
	}
	syntax, ok := f.Values.Syntax.(*valueSyntax)
	if !ok || !syntax.complexReturns[d.NameSpan] {
		return nil, false, nil
	}
	if f.Values.Reassigned[d.NameSpan] {
		return nil, true, nil
	}
	if err := ensureReaching(p.ctx, p.graph, []string{t.Path}, p.limit); err != nil {
		return nil, false, err
	}
	summary := p.graph.Nodes[t.Ref].Summary
	if summary.Coverage() == ir.PartialReturns {
		return nil, !p.optional, nil
	}
	returns := summary.SynchronousReturns()
	if err := p.graph.ChargeFlow(len(returns)); err != nil {
		return nil, false, err
	}
	var out []tsprogram.Projection
	for _, site := range returns {
		out = append(out, tsprogram.Projection{Operand: pkg.Location{Path: t.Path, StartByte: site.Start, EndByte: site.End}, Return: true})
	}
	return out, true, nil
}

var (
	_ resource.Analyzer = (*receiverAnalysis)(nil)
	_ resource.Resource = (*receiverAnalysis)(nil)
)

// Simple copies can be read without solving control flow or indexing writes.
func (p *receiverFlow) reader() *modulecall.Resolver {
	if p.resolver == nil {
		if p.writes == nil {
			p.resolver = modulecall.NewResolver(p.ctx, p.graph)
		} else {
			p.resolver = p.writes.Resolver(p.ctx)
		}
	}
	return p.resolver
}

func (p *receiverFlow) prepareWrites() error {
	if p.writes != nil {
		return p.ctx.Err()
	}
	if err := p.receiverAnalysis.Analyze(p.ctx); err != nil {
		return err
	}
	p.resolver = nil // Discard a reader created before writes were needed.
	return nil
}

// +spec=Publish a document's write and setter indexes together. A failed
// setter lookup must never make a later request appear ready.
// +link=component://docs/resource.md#计算与释放契约
func (p *receiverAnalysis) Analyze(ctx context.Context) error {
	if err := ctx.Err(); err != nil || p.writes != nil {
		return err
	}
	paths := []string{p.path}
	if err := ensureReaching(ctx, p.graph, paths, p.limit); err != nil {
		return err
	}
	writes := modulecall.NewWriteIndex(p.graph, paths)
	if err := writes.Analyze(ctx); err != nil {
		return err
	}
	pending := *p
	pending.writes = writes
	if err := pending.indexSetters(ctx); err != nil {
		writes.Release()
		return err
	}
	if err := ctx.Err(); err != nil {
		writes.Release()
		return err
	}
	p.writes, p.setters, p.uncertain = writes, pending.setters, pending.uncertain
	return nil
}

func (p *receiverAnalysis) Release() {
	if p.writes != nil {
		p.writes.Release()
	}
	p.writes = nil
	p.setters, p.uncertain = nil, nil
}

type reachingOperands struct {
	requirePresent bool
	sites          []Span
	changed        bool
}

// +spec=Only concrete constructions that reach this read can separate
// structurally compatible classes. A later definite assignment kills
// earlier uncertainty. A join retaining any unknown value has no proof.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func (p *receiverFlow) instances(loc ir.SourceLocation) (reachingOperands, error) {
	gap := reachingOperands{changed: true}
	if err := p.prepareWrites(); err != nil {
		return gap, err
	}
	defs := p.reader().Definitions(loc)
	if defs.MayBeUnbound || len(defs.Sites) == 0 {
		return gap, nil
	}
	if err := p.graph.ChargeFlow(len(defs.Sites)); err != nil {
		return gap, err
	}
	var sites []Span
	for _, store := range defs.Sites {
		source := p.values.WriteSources[store]
		if choices := p.values.Alternatives[source]; len(choices) > 0 {
			if err := p.graph.ChargeFlow(len(choices)); err != nil {
				return gap, err
			}
			for _, choice := range choices {
				if !p.syntax.constructors[choice] {
					return gap, nil
				}
				sites = append(sites, choice)
			}
			continue
		}
		if !p.syntax.constructors[source] {
			return gap, nil
		}
		sites = append(sites, source)
	}
	return reachingOperands{changed: true, sites: sites}, nil
}

func (p *receiverFlow) read(at Span, call bool) (reachingOperands, error) {
	gap := reachingOperands{changed: true}
	if at.End == 0 || p.active[at] {
		return gap, nil
	}
	if err := p.ctx.Err(); err != nil {
		return gap, err
	}
	if err := p.graph.ChargeFlow(1); err != nil {
		return gap, err
	}
	if p.active == nil {
		p.active = make(map[Span]bool)
	}
	p.active[at] = true
	defer delete(p.active, at)
	v := p.values
	expr := v.Values[at]
	original := reachingOperands{sites: []Span{at}}
	if pair, ok := p.syntax.fallback[at]; ok && !call && len(v.MemberWrites) == 0 && len(p.syntax.calls) == 0 {
		left := v.Values[pair[0]]
		root := v.MemberRoots[pair[0]]
		if left.Name != "" && len(v.Alternatives[root]) > 0 {
			fields, err := p.reader().CopiedField(p.path, left.Input, left.Name, Span{})
			if err != nil || fields.Unknown {
				return gap, err
			}
			if fields.Absent {
				return p.join(append(fields.Sites, pair[1]), false)
			}
		}
	}
	loc := ir.SourceLocation{Path: p.path, Span: at}
	switch expr.Op {
	case ir.AliasValue:
		next, err := p.read(expr.Input, call)
		if err != nil || next.changed {
			return next, err
		}
	case ir.ValueName:
		decl := p.graph.Resolution.Names.At(loc).ValueSite
		// +spec=The SDK can retain a pre-jump guard through break or
		// continue despite a finally assignment. Reject a stale selection
		// only if that store reaches the read without reaching the check.
		// +link=component://docs/compiler/analysis.md#异常控制流
		if check := p.syntax.cleanupChecks[at]; check.End != 0 {
			if err := p.prepareWrites(); err != nil {
				return gap, err
			}
			before := p.reader().Definitions(ir.SourceLocation{Path: p.path, Span: check})
			after := p.reader().Definitions(loc)
			if err := p.graph.ChargeFlow(len(before.Sites) + len(after.Sites)); err != nil {
				return gap, err
			}
			checked := map[Span]bool{}
			for _, store := range before.Sites {
				checked[store] = true
			}
			for _, store := range after.Sites {
				if p.syntax.cleanupStores[store] && !checked[store] {
					return gap, nil
				}
			}
		}
		if !call && at == p.use && p.syntax.instanceReads[at] && decl.Path == p.path && !v.CapturedWrites[decl.Span] {
			return p.instances(loc)
		}
		if decl.Path != p.path || decl.End == 0 || p.syntax.annotated[decl.Span] {
			return original, nil
		}
		if v.CapturedWrites[decl.Span] {
			return gap, nil
		}
		// +spec=An iteration binding or destructured parameter can have
		// a checker type without an initializer to project. A capture
		// alone does not supply a replacement value.
		// +link=component://docs/compiler/analysis.md#闭包捕获
		input := v.WriteSources[decl.Span]
		if input.End == 0 && v.Values[decl.Span].Op == ir.MemberValue {
			input = decl.Span
		}
		if v.Reassigned[decl.Span] || p.syntax.captures[at] && input.End != 0 && v.Values[decl.Span].Op != ir.AliasValue {
			if err := p.prepareWrites(); err != nil {
				return gap, err
			}
			defs := p.reader().Definitions(loc)
			if defs.MayBeUnbound || len(defs.Sites) == 0 {
				return gap, nil
			}
			return p.fromStores(defs.Sites, Span{}, Span{}, call)
		}
		if input.End != 0 {
			next, err := p.read(input, call)
			if call && next.sites != nil && v.Values[next.sites[0]].Op == ir.MemberValue {
				next.changed = true
			}
			if err != nil || next.changed {
				return next, err
			}
		}
	case ir.MemberValue:
		if expr.Name == "" {
			return original, nil
		}
		root := v.MemberRoots[at]
		if len(v.MemberWrites) > 0 || len(p.syntax.calls) > 0 && root.End != 0 {
			if err := p.prepareWrites(); err != nil {
				return gap, err
			}
			if p.uncertain[ir.FlowVariable{Receiver: root, Name: expr.Name}] {
				return gap, nil
			}
			if p.reader().Replaced(loc, expr) {
				return gap, nil
			}
			defs := p.reader().Definitions(loc)
			if p.syntax.captures[at] && len(defs.Sites) == 0 {
				return gap, nil
			}
			if len(defs.Sites) > 0 {
				if defs.MayBeUnbound {
					return gap, nil
				}
				if len(defs.Sites) != 1 || defs.Sites[0] != root {
					return p.fromStores(defs.Sites, root, at, call)
				}
			}
		}
		if input := p.syntax.rest[root]; input.End != 0 {
			origin := v.Origins[input].Root
			slot := ir.FlowVariable{Receiver: origin, Name: expr.Name, Scope: p.graph.Scope.Files[p.path].Lexical.ScopeAt(origin)}
			load := ir.FlowAccess{Variable: slot, Span: root, Kind: ir.LoadName, Snapshot: true}
			if _, ok := p.graph.Reaching[p.path].Snapshots[load]; ok {
				sources, err := p.reader().CopiedField(p.path, input, expr.Name, root)
				if err != nil || sources.Unknown || sources.Absent {
					return gap, err
				}
				return p.join(sources.Sites, call)
			}
		}
		if !call && v.Literals[root].Shape != nil {
			// A discriminated annotation still owns the selected variant.
			// A surviving sibling initializer cannot override a later tag.
			owner := p.graph.Resolution.Names.At(ir.SourceLocation{Path: p.path, Span: expr.Input}).ValueSite
			if owner.Path == p.path && p.syntax.annotated[owner.Span] {
				return original, nil
			}
		}
		if !call && v.Literals[root].Shape != nil && v.Literals[root].Fields[expr.Name].Value.End == 0 && p.typedSpread(root) {
			return original, nil
		}
		if v.Literals[root].Shape != nil || len(v.Alternatives[root]) > 0 || call && p.conditionalObject(expr.Input) {
			input := expr.Input
			if len(v.Alternatives[root]) != 0 && v.Values[input].Op == ir.MemberValue {
				// A stable enclosing property already identifies this
				// allocation, including a guard on that same nested path.
				input = root
			}
			sources, err := p.reader().CopiedField(p.path, input, expr.Name, Span{})
			// Missing alternatives can be excluded at the use by a later
			// SDK guard, including a guard on a copied local.
			if err == nil && !call && len(v.Alternatives[root]) != 0 && sources.Absent && !sources.Unknown {
				if len(sources.Sites) < 2 || at != p.use {
					return original, nil
				}
				result, err := p.join(sources.Sites, false)
				result.requirePresent = !p.optional
				return result, err
			}
			if err != nil || sources.Unknown || sources.Absent && !p.optional {
				return gap, err
			}
			if p.optional {
				filtered := sources.Sites[:0]
				for _, source := range sources.Sites {
					if !p.syntax.nullish[source] {
						filtered = append(filtered, source)
					}
				}
				sources.Sites = filtered
			}
			return p.join(sources.Sites, call)
		}
		if call {
			if field := v.Literals[root].Fields[expr.Name].Value; field.End != 0 && v.Values[field].Op == ir.ValueName {
				return p.join([]Span{field}, call)
			}
		}
	}
	if call && len(v.Alternatives[at]) > 0 {
		return p.join(v.Alternatives[at], call)
	}
	return original, nil
}

// +spec=The first spread supplies a fallback only on alternatives missing
// the requested key. Require a stable factory and let the SDK verify that
// its result actually supplies a required data property.
func (p *receiverFlow) spreadFallback(root Span, key string) (Span, reachingOperands, error) {
	parts, _ := p.values.Literals[root].Shape.(literalOrder)
	if len(parts) < 2 || !parts[0].Spread {
		return Span{}, reachingOperands{}, nil
	}
	base := parts[0].Input
	factory := p.values.Values[base]
	if factory.Op != ir.CallResult || len(p.values.Arguments[base]) != 0 {
		return Span{}, reachingOperands{}, nil
	}
	suffix, err := p.reader().CopiedSuffix(p.path, root, parts[1:], key)
	if err != nil || !suffix.Absent || suffix.Unknown || len(suffix.Sites) == 0 {
		return Span{}, reachingOperands{}, err
	}
	targets := p.graph.Resolution.Names.At(ir.SourceLocation{Path: p.path, Span: factory.Input}).Targets
	gap := reachingOperands{changed: true}
	if len(targets) != 1 || !targets[0].IsDeclaration() || targets[0].Confidence != ir.Exact {
		return Span{}, gap, nil
	}
	t := targets[0]
	f := p.graph.Scope.Files[t.Path]
	d := f.Declarations[t.Declaration]
	if d.Kind != "function" || f.Values == nil || f.Values.Reassigned[d.NameSpan] {
		return Span{}, gap, nil
	}
	result, err := p.join(suffix.Sites, false)
	return base, result, err
}

func (p *receiverFlow) conditionalObject(at Span) bool {
	if p.values.Values[at].Op == ir.ValueName {
		decl := p.graph.Resolution.Names.At(ir.SourceLocation{Path: p.path, Span: at}).ValueSite
		if decl.Path != p.path || p.values.Reassigned[decl.Span] {
			return false
		}
		at = p.values.WriteSources[decl.Span]
	}
	return len(p.values.Alternatives[at]) != 0
}

func (p *receiverFlow) fromStores(stores []Span, root, read Span, call bool) (reachingOperands, error) {
	initial := false
	inputs := make([]Span, 0, len(stores))
	coalesced := false
	for _, at := range stores {
		coalesced = coalesced || p.syntax.coalescing[at]
	}
	for _, at := range stores {
		if at == root {
			key := p.values.Values[read].Name
			if obj, ok := p.values.Literals[root]; ok {
				if obj.Shape != nil {
					sources, err := p.reader().CopiedField(p.path, root, key, Span{})
					if err != nil || sources.Unknown || sources.Absent {
						return reachingOperands{changed: true}, err
					}
					inputs = append(inputs, sources.Sites...)
				} else {
					inputs = append(inputs, obj.Fields[key].Value)
				}
			} else {
				// Include the checker's original declaration on the
				// branch with no replacement.
				initial = true
			}
			continue
		}
		source := p.values.WriteSources[at]
		if input := p.setters[at]; input.End != 0 {
			source = input
		}
		if source.End == 0 && p.values.Values[at].Op == ir.MemberValue {
			if _, store := p.values.MemberWrites[at]; !store {
				source = at
			}
		}
		if coalesced && !p.syntax.coalescing[at] {
			if choices := p.values.Alternatives[source]; len(choices) > 0 {
				for _, choice := range choices {
					if !p.syntax.nullish[choice] {
						inputs = append(inputs, choice)
					}
				}
				continue
			}
			if p.syntax.nullish[source] {
				continue
			}
		}
		inputs = append(inputs, source)
	}
	out, err := p.join(inputs, call)
	if initial && (len(inputs) == 0 || len(out.sites) > 0) {
		out.sites = append(out.sites, read)
	}
	return out, err
}

func (p *receiverFlow) join(inputs []Span, call bool) (reachingOperands, error) {
	out := reachingOperands{changed: true}
	for _, input := range inputs {
		part, err := p.read(input, call)
		if err != nil || len(part.sites) == 0 {
			return reachingOperands{changed: true}, err
		}
		if err := p.graph.ChargeFlow(len(part.sites)); err != nil {
			return reachingOperands{}, err
		}
		out.sites = append(out.sites, part.sites...)
	}
	return out, nil
}
