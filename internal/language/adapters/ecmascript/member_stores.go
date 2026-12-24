package ecmascript

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// An installation is a possible object written to a parent slot. Only a
// straight-line assignment can prove the old object was disconnected.
type installation struct {
	at     ir.SourceLocation
	value  operand
	direct bool
	via    Span
}

type installations map[mutation][]installation

// +spec=Pair the receiver and RHS from the same application. A setter
// establishes at most a write effect, never a positive invocation proof.
// +link=component://docs/analysis.md#属性中的函数值
func (r *resolver) installations(paths []string) (installations, error) {
	all := installations{}
	for _, path := range paths {
		f := r.graph.Scope.Files[path]
		v := f.Values
		if v == nil {
			continue
		}
		for site, store := range v.MemberWrites {
			expr := v.Values[site]
			root := ir.SourceLocation{Path: path, Span: v.Origins[expr.Input].Root}
			if root.End == 0 {
				continue
			}
			rhs := v.WriteSources[site]
			if err := r.graph.ChargeFlow(1); err != nil {
				return nil, err
			}
			if err := r.ctx.Err(); err != nil {
				return nil, err
			}
			// A local static store already participates in reaching definitions.
			if v.MemberRoots[site].End == 0 {
				slot := mutation{root, expr.Name}
				all[slot] = append(all[slot], installation{
					at:     ir.SourceLocation{Path: path, Span: site},
					value:  operand{SourceLocation: ir.SourceLocation{Path: path, Span: rhs}},
					direct: v.Evaluations[site].Direct,
				})
			}
			if len(r.inputs[root]) != 0 {
				if err := r.forwardStore(all, expr.Name, formalPair{root, rhs, store.Setter}); err != nil {
					return nil, err
				}
			}
		}
	}
	return all, nil
}

// Parameter sites identify their owner. Keep may and must paths separate
// even when a forwarding cycle revisits the same ordered pair.
type formalPair struct {
	receiver ir.SourceLocation
	rhs      Span
	direct   bool
}

func (r *resolver) forwardStore(all installations, key string, seed formalPair) error {
	queue := []formalPair{seed}
	seen := map[formalPair]bool{seed: true}
	for len(queue) > 0 {
		pair := queue[0]
		queue = queue[1:]
		args := r.inputs[pair.receiver]
		if err := r.graph.ChargeFlow(1 + len(args)); err != nil {
			return err
		}
		if err := r.ctx.Err(); err != nil {
			return err
		}
		owner := r.graph.Scope.Files[pair.receiver.Path]
		rhs := owner.Values.Origins[pair.rhs].Root
		for _, b := range args {
			arg := r.argument(b, true)
			if arg.End == 0 {
				continue
			}
			caller := r.graph.Scope.Files[arg.Path].Values
			target := caller.Origins[arg.Span]
			if target.Root.End == 0 {
				continue
			}
			root := ir.SourceLocation{Path: arg.Path, Span: target.Root}
			next := installation{at: b.Site, via: target.Read}
			params := owner.Values.ParameterSites[owner.Declarations[b.Callee.Declaration].NameSpan]
			if err := r.graph.ChargeFlow(len(params)); err != nil {
				return err
			}
			if slot := slices.Index(params, rhs); slot < 0 || rhs.End == 0 {
				next.value = operand{
					SourceLocation: ir.SourceLocation{Path: pair.receiver.Path, Span: pair.rhs},
					frame:          &application{site: b.Site, target: b.Callee},
				}
			} else {
				// Change only the slot. The same application supplies both
				// actuals, even across permutations or multiple callers.
				b.Slot = slot
				next.value.SourceLocation = r.argument(b, true)
				event := caller.Evaluations[b.Site.Span]
				next.direct = pair.direct && b.Operand(r.graph).End != 0 && event.Direct
				value := ir.SourceLocation{Path: arg.Path, Span: caller.Origins[next.value.Span].Root}
				up := formalPair{root, value.Span, next.direct && event.Forwarder}
				if !seen[up] && len(r.inputs[root]) != 0 && len(r.inputs[value]) != 0 {
					seen[up] = true
					queue = append(queue, up)
				}
			}
			dest := mutation{root, key}
			all[dest] = append(all[dest], next)
		}
	}
	return nil
}

// Decide destinations at receiver evaluation. Invalidation starts later,
// when the leaf assignment commits, so a prior function copy keeps its value.
func (r *resolver) redirectStores(paths []string) (map[ir.SourceLocation]bool, error) {
	all, err := r.installations(paths)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	redirected := map[ir.SourceLocation]bool{}
	for _, path := range paths {
		v := r.graph.Scope.Files[path].Values
		if v == nil {
			continue
		}
		detached := map[Span]bool{}
		for site := range v.MemberWrites {
			parent := v.MemberPaths[site].Receiver
			if parent.End == 0 {
				continue
			}
			read := ir.SourceLocation{Path: path, Span: parent}
			commit := ir.SourceLocation{Path: path, Span: site}
			root := ir.SourceLocation{Path: path, Span: v.MemberRoots[parent]}
			key := v.Values[parent].Name
			count := 0
			definite := false
			for _, name := range []string{key, ""} {
				for _, next := range all[mutation{root, name}] {
					if err := r.graph.ChargeFlow(1); err != nil {
						return nil, err
					}
					if r.before(read, next.at) {
						continue
					}
					count++
					q := next.value
					q.effectAt = commit
					if err := r.invalidate(q, v.Values[site].Name); err != nil {
						return nil, err
					}
					definite = name != "" && next.direct && r.before(next.at, read) &&
						all.stable(v, path, next.via) && disjoint(v, read, q)
				}
			}
			if count == 1 && definite {
				redirected[commit] = true
				detached[site] = true
			}
		}
		if len(detached) > 0 {
			if err := r.replay(path, detached); err != nil {
				return nil, err
			}
		}
	}
	return redirected, nil
}

// Distinct object literals have independent identities. A type or a
// different spelling of the receiver is insufficient.
func disjoint(v *ir.ValueFlow, read ir.SourceLocation, value operand) bool {
	if value.Path != read.Path || value.frame != nil {
		return false
	}
	old, fresh := v.Origins[read.Span], v.Origins[value.Span]
	field := v.Literals[v.MemberRoots[read.Span]].Fields[v.Values[read.Span].Name]
	return field.Value.End != 0 && fresh.Read.End == 0 && old.Root != fresh.Root &&
		v.Values[old.Root].Op == ir.ObjectValue && v.Values[fresh.Root].Op == ir.ObjectValue
}

// A disconnected store is transparent to its former receiver. Expand
// only the affected joins and keep the original read's entry definition.
func (r *resolver) replay(path string, detached map[Span]bool) error {
	if r.prior == nil {
		r.prior = map[ir.SourceLocation]ir.DefinitionSet{}
	}
	uses := r.graph.Index.Reaching[path].Uses
	for site, defs := range uses {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		if err := r.graph.ChargeFlow(1 + len(defs.Sites)); err != nil {
			return err
		}
		if !slices.ContainsFunc(defs.Sites, func(s Span) bool { return detached[s] }) {
			continue
		}
		out := ir.DefinitionSet{MayBeUnbound: defs.MayBeUnbound}
		seen := map[Span]bool{}
		queue := slices.Clone(defs.Sites)
		for len(queue) > 0 {
			at := queue[0]
			queue = queue[1:]
			if seen[at] {
				continue
			}
			seen[at] = true
			if !detached[at] {
				out.Sites = append(out.Sites, at)
				continue
			}
			prior := uses[at]
			if err := r.graph.ChargeFlow(1 + len(prior.Sites)); err != nil {
				return err
			}
			out.MayBeUnbound = out.MayBeUnbound || prior.MayBeUnbound || len(prior.Sites) == 0
			queue = append(queue, prior.Sites...)
		}
		r.prior[ir.SourceLocation{Path: path, Span: site}] = out
	}
	return nil
}

func (r *resolver) definitions(at ir.SourceLocation) ir.DefinitionSet {
	if defs, ok := r.prior[at]; ok {
		return defs
	}
	return r.graph.Index.Reaching[at.Path].Uses[at.Span]
}

// A receiver passed via an earlier alias must itself have a stable origin.
func (all installations) stable(v *ir.ValueFlow, path string, read Span) bool {
	if read.End == 0 {
		return true
	}
	at := ir.SourceLocation{Path: path, Span: v.MemberRoots[read]}
	return at.End != 0 && v.MemberPaths[read] == (ir.MemberPath{}) &&
		len(all[mutation{at, v.Values[read].Name}]) == 0 && len(all[mutation{at, ""}]) == 0
}

// A fresh traversal can use the replacement's slots only when the
// selected parent store is the unique reaching definition.
func (r *resolver) rebound(path string, site Span) bool {
	v := r.graph.Scope.Files[path].Values
	parent := v.MemberPaths[site].Receiver
	store := v.MemberPaths[parent].Store
	if store.End == 0 || r.receiverChanged(path, parent) {
		return false
	}
	at := ir.SourceLocation{Path: path, Span: parent}
	defs := r.definitions(at)
	return !defs.MayBeUnbound && len(defs.Sites) == 1 && defs.Sites[0] == store &&
		!r.replaced(operand{SourceLocation: at}, v.Values[parent])
}
