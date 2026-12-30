package binding

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// One unit contains one named export, or all exports of a document
// participating in a wildcard route. Only this pass owns the adjacency.
type exportUnit struct {
	previous        []int
	users, sources  []*exportUnit
	changed, needed bool
}

type exportPlan map[ir.ExportKey]*exportUnit

// A wildcard can create keys absent from the rule list. Group both ends
// before indexing any named rules so explicit shadowing is replayed too.
func (p exportPlan) unit(key ir.ExportKey) *exportUnit {
	if u := p[key]; u != nil {
		return u
	}
	return p[ir.ExportKey{Path: key.Path, Wildcard: true}]
}

func (p exportPlan) ensure(key ir.ExportKey) *exportUnit {
	if u := p.unit(key); u != nil {
		return u
	}
	u := new(exportUnit)
	p[key] = u
	return u
}

// +spec=Replacing a rule can retract a proof, including the last support
// for a cycle. Invalidate transitively before admitting any prior binding.
// +link=component://docs/resource.md#跨批次复用导出绑定
func planExports(ctx context.Context, old, rules []ir.ExportRule) (exportPlan, error) {
	plan := make(exportPlan, len(rules))
	// Removed wildcard routes still own bindings in the previous table.
	for _, set := range [][]ir.ExportRule{old, rules} {
		for i := range set {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			r := &set[i]
			if r.Key.Wildcard || r.From.Wildcard {
				plan.ensure(ir.ExportKey{Path: r.Key.Path, Wildcard: true})
			}
			if r.From.Wildcard {
				plan.ensure(ir.ExportKey{Path: r.From.Path, Wildcard: true})
			}
		}
	}
	for i := range old {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		d := plan.ensure(old[i].Key)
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
		d := plan.ensure(r.Key)
		if !d.changed {
			if len(d.previous) == 0 || d.previous[0] < last || old[d.previous[0]] != *r {
				d.changed = true
			} else {
				last, d.previous = d.previous[0], d.previous[1:]
			}
		}
		if r.From.Path != "" {
			source := plan.ensure(r.From)
			source.users = append(source.users, d)
			d.sources = append(d.sources, source)
		}
	}
	// Removing a route changes its destination's own rules. Current routes
	// suffice to find all subsequent users, even if a source disappeared.
	var queue []*exportUnit
	for _, d := range plan {
		if d.changed || len(d.previous) > 0 {
			d.changed = true
			queue = append(queue, d)
		}
	}
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, d := range queue[i].users {
			if !d.changed {
				d.changed = true
				queue = append(queue, d)
			}
		}
	}
	// Replay upstream rules in their original order. Published bindings
	// have already lost the original strengths of ambiguous candidates.
	for _, d := range queue {
		d.needed = true
	}
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, d := range queue[i].sources {
			if !d.needed {
				d.needed = true
				queue = append(queue, d)
			}
		}
	}
	return plan, nil
}
