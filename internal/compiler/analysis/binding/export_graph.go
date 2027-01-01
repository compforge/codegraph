package binding

import (
	"context"
	"iter"
	"maps"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg/graph"
)

// exportDependencies borrows the ordered rules of one pass. Only
// forwarding rules form edges. Local declarations can be isolates.
type exportDependencies struct {
	rules []ir.ExportRule
	nodes map[ir.ExportKey]*exportNode
	next  []exportLinks
}

// One-based rule ordinals reserve zero for the end of each list.
type exportLinks struct{ out, in int }

type exportNode struct {
	exportLinks
	explicit bool
	unit     exportUnit
}

var _ graph.Graph[ir.ExportKey, *ir.ExportRule] = (*exportDependencies)(nil)

func indexExports(ctx context.Context, rules []ir.ExportRule) (*exportDependencies, error) {
	g := &exportDependencies{
		rules: rules,
		nodes: make(map[ir.ExportKey]*exportNode, len(rules)),
		next:  make([]exportLinks, len(rules)),
	}
	// Prepending in reverse preserves first discovery order in both directions.
	for i := len(rules) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := &rules[i]
		dest := g.ensure(r.Key)
		dest.explicit = !r.Key.Wildcard
		if r.From.Path != "" {
			source := g.ensure(r.From)
			g.next[i].out, source.out = source.out, i+1
			g.next[i].in, dest.in = dest.in, i+1
		}
	}
	return g, nil
}

func (g *exportDependencies) ensure(key ir.ExportKey) *exportNode {
	n := g.nodes[key]
	if n == nil {
		n = new(exportNode)
		g.nodes[key] = n
	}
	return n
}

func (g *exportDependencies) explicit(key ir.ExportKey) bool {
	n := g.nodes[key]
	return n != nil && n.explicit
}

func (g *exportDependencies) Nodes() iter.Seq[ir.ExportKey] { return maps.Keys(g.nodes) }

func (g *exportDependencies) Outgoing(key ir.ExportKey) iter.Seq[*ir.ExportRule] {
	return func(yield func(*ir.ExportRule) bool) {
		n := g.nodes[key]
		if n == nil {
			return
		}
		for id := n.out; id != 0; id = g.next[id-1].out {
			if !yield(&g.rules[id-1]) {
				return
			}
		}
	}
}

func (g *exportDependencies) Incoming(key ir.ExportKey) iter.Seq[*ir.ExportRule] {
	return func(yield func(*ir.ExportRule) bool) {
		n := g.nodes[key]
		if n == nil {
			return
		}
		for id := n.in; id != 0; id = g.next[id-1].in {
			if !yield(&g.rules[id-1]) {
				return
			}
		}
	}
}
