package binding

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// One unit contains one named export, or all exports of a document
// participating in a wildcard route.
type exportUnit struct {
	previous        []int
	changed, needed bool
}

type exportPlan struct {
	deps        *exportDependencies
	incremental bool
	starred     map[string][]ir.ExportKey
}

// A wildcard can create bindings without a named rule. Only the
// invalidation scope widens to the file. Rule endpoints stay exact.
func (p *exportPlan) unitKey(key ir.ExportKey) ir.ExportKey {
	if _, ok := p.starred[key.Path]; ok {
		return ir.ExportKey{Path: key.Path, Wildcard: true}
	}
	return key
}

func (p *exportPlan) unit(key ir.ExportKey) *exportUnit {
	return &p.deps.nodes[p.unitKey(key)].unit
}

// +spec=Replacing a rule can retract a proof, including the last support
// for a cycle. Invalidate transitively before admitting any prior binding.
// +link=component://docs/resource.md#跨批次复用导出绑定
func planExports(ctx context.Context, old, rules []ir.ExportRule) (*exportPlan, error) {
	deps, err := indexExports(ctx, rules)
	if err != nil {
		return nil, err
	}
	plan := &exportPlan{deps: deps, incremental: len(old) > 0}
	if !plan.incremental {
		return plan, nil
	}
	if err := plan.groupWildcards(ctx, old); err != nil {
		return nil, err
	}
	for i := range old {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Removed names remain isolated unless a current rule still reads them.
		d := &deps.ensure(plan.unitKey(old[i].Key)).unit
		d.previous = append(d.previous, i)
	}
	// Among unchanged units the relative rule order must also be
	// unchanged. The FIFO solver breaks ties by first discovery.
	last := -1
	for i := range rules {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := &rules[i]
		d := plan.unit(r.Key)
		if !d.changed {
			if len(d.previous) == 0 || d.previous[0] < last || old[d.previous[0]] != *r {
				d.changed = true
			} else {
				last, d.previous = d.previous[0], d.previous[1:]
			}
		}
	}

	if err := plan.propagate(ctx); err != nil {
		return nil, err
	}
	return plan, nil
}

func (p *exportPlan) groupWildcards(ctx context.Context, old []ir.ExportRule) error {
	starred := map[string][]ir.ExportKey{}
	// Removed wildcard routes still own bindings in the previous table.
	for _, set := range [][]ir.ExportRule{old, p.deps.rules} {
		for i := range set {
			if err := ctx.Err(); err != nil {
				return err
			}
			r := &set[i]
			if r.Key.Wildcard || r.From.Wildcard {
				starred[r.Key.Path] = nil
			}
			if r.From.Wildcard {
				starred[r.From.Path] = nil
			}
		}
	}
	p.starred = starred
	for path := range starred {
		p.deps.ensure(ir.ExportKey{Path: path, Wildcard: true})
	}
	if len(starred) > 0 {
		for key := range p.deps.Nodes() {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, ok := starred[key.Path]; ok {
				starred[key.Path] = append(starred[key.Path], key)
			}
		}
	}
	return nil
}

func (p *exportPlan) propagate(ctx context.Context) error {
	// Invalidation groups may span a whole file. Traversal and propagation
	// always use the precise endpoints of its current forwarding rules.
	var queue []ir.ExportKey
	enqueue := func(key ir.ExportKey) {
		if names, ok := p.starred[key.Path]; ok {
			queue = append(queue, names...)
		} else {
			queue = append(queue, key)
		}
	}
	// Removing a route changes its destination's own rules. Current routes
	// suffice to find all subsequent users, even if a source disappeared.
	for key, node := range p.deps.nodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		d := &node.unit
		if d.changed || len(d.previous) > 0 {
			d.changed, d.needed = true, true
			enqueue(key)
		}
	}
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		for r := range p.deps.Outgoing(queue[i]) {
			if d := p.unit(r.Key); !d.changed {
				d.changed, d.needed = true, true
				enqueue(r.Key)
			}
		}
	}
	// Replay upstream rules in their original order. Published bindings
	// have already lost the original strengths of ambiguous candidates.
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		for r := range p.deps.Incoming(queue[i]) {
			if d := p.unit(r.From); !d.needed {
				d.needed = true
				enqueue(r.From)
			}
		}
	}
	return ctx.Err()
}
