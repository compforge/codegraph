package binding

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// The previous rules and bindings live on the graph. Only this pass needs
// the reverse routes and the queue, both at document granularity.
type exportDocument struct {
	previous        []int
	users, sources  []*exportDocument
	changed, needed bool
}

type exportPlan map[string]*exportDocument

// +spec=Replacing a rule can retract a proof, including the last support
// for a cycle. Invalidate transitively before admitting any prior binding.
// +link=component://docs/resource.md#跨批次复用导出绑定
func planExports(ctx context.Context, old, rules []ir.ExportRule) (exportPlan, error) {
	docs := exportPlan{}
	document := func(path string) *exportDocument {
		if docs[path] == nil {
			docs[path] = &exportDocument{}
		}
		return docs[path]
	}
	for i := range old {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		d := document(old[i].Key.Path)
		d.previous = append(d.previous, i)
	}
	// Among unchanged documents the relative rule order must also be
	// unchanged. The FIFO solver breaks ties by first discovery.
	last := -1
	for i := range rules {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := &rules[i]
		d := document(r.Key.Path)
		if !d.changed {
			if len(d.previous) == 0 || d.previous[0] < last || old[d.previous[0]] != *r {
				d.changed = true
			} else {
				last, d.previous = d.previous[0], d.previous[1:]
			}
		}
		if r.From.Path != "" {
			source := document(r.From.Path)
			source.users = append(source.users, d)
			d.sources = append(d.sources, source)
		}
	}
	// Removing a route changes its destination's own rules. Current routes
	// suffice to find all subsequent users, even if a source disappeared.
	var queue []*exportDocument
	for _, d := range docs {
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
	return docs, nil
}
