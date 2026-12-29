package binding

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/fixpoint"
	"github.com/compforge/codegraph/internal/ir"
)

type exportKind uint8

const (
	exportItem exportKind = iota
	exportDeclaration
	exportValue
	exportBoundary
)

type exportFact struct {
	key      ir.ExportKey
	kind     exportKind
	boundary ir.ExportBoundary
	external ir.ExternalSymbol
	space    ir.BindingSpace
	target   ir.Ref
}

type exportProof struct {
	fact       exportFact
	confidence ir.Confidence
}

// First discovery fixes candidate order. A stronger proof updates the same
// task even if the earlier proof has already propagated.
type exportClosure struct {
	byFact map[exportFact]*fixpoint.Task[exportProof]
	order  []*exportProof
	work   fixpoint.Worklist[exportProof]
	limit  int
}

func (c *exportClosure) offer(f exportFact, confidence ir.Confidence) error {
	t := c.byFact[f]
	if t == nil {
		if len(c.order) >= c.limit {
			return ir.ErrEvidenceLimit
		}
		t = &fixpoint.Task[exportProof]{State: exportProof{f, confidence}}
		c.byFact[f] = t
		c.order = append(c.order, &t.State)
	} else {
		if t.State.confidence.Stronger(confidence) == t.State.confidence {
			return nil
		}
		t.State.confidence = confidence
	}
	c.work.Schedule(t)
	return nil
}

// +spec=Link exports after every language has contributed. Propagate a proof only when it is new or stronger.
// +link=component://docs/compiler/README.md
func LinkExports(ctx context.Context, g *ir.Graph, limit int) error {
	if len(g.Preparation.ExportRules) == 0 {
		return ctx.Err()
	}
	explicit := map[ir.ExportKey]bool{}
	routes := map[ir.ExportKey][]ir.ExportRule{}
	closure := exportClosure{byFact: make(map[exportFact]*fixpoint.Task[exportProof]), limit: g.Remaining(limit)}
	for _, r := range g.Preparation.ExportRules {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !r.Key.Wildcard {
			explicit[r.Key] = true
		}
		if r.From.Path != "" {
			routes[r.From] = append(routes[r.From], r)
		}
		if r.Boundary != 0 {
			origin := r.External
			origin.TypeOnly = r.Boundary == ir.ExportExternal && r.TypeOnly
			fact := exportFact{key: r.Key, kind: exportBoundary, boundary: r.Boundary, external: origin}
			if err := closure.offer(fact, r.Confidence); err != nil {
				return err
			}
		}
		if r.Item != (ir.Ref{}) {
			if err := closure.offer(exportFact{key: r.Key, kind: exportItem, target: r.Item}, ir.Exact); err != nil {
				return err
			}
		}
		if r.Declaration != (ir.Ref{}) {
			if err := closure.offer(exportFact{key: r.Key, kind: exportDeclaration, target: r.Declaration, space: r.Space}, ir.Exact); err != nil {
				return err
			}
			if !r.TypeOnly && r.Space&ir.ValueSpace != 0 {
				if err := closure.offer(exportFact{key: r.Key, kind: exportValue, target: r.Declaration}, ir.Exact); err != nil {
					return err
				}
			}
		}
	}
	err := closure.work.Solve(ctx, func(t *fixpoint.Task[exportProof]) error {
		f := t.State.fact
		// Named re-exports have their own navigation node. A wildcard
		// forwards the source item itself unless a local export wins.
		sources := []ir.ExportKey{f.key, {Path: f.key.Path, Wildcard: true}}
		if f.key.Wildcard {
			sources = sources[:1]
		}
		for _, source := range sources {
			for _, r := range routes[source] {
				if err := ctx.Err(); err != nil {
					return err
				}
				if f.kind == exportValue && r.TypeOnly {
					continue
				}
				dest := r.Key
				if source.Wildcard {
					dest.Name, dest.Wildcard = f.key.Name, f.key.Wildcard
					if !dest.Wildcard && (r.Exclude != "" && dest.Name == r.Exclude || explicit[dest]) {
						continue
					}
				} else if f.kind == exportItem {
					continue
				}
				next := f
				next.key = dest
				if next.boundary == ir.ExportExternal && r.TypeOnly {
					next.external.TypeOnly = true
				}
				if err := closure.offer(next, t.State.confidence.Weaker(r.Confidence)); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	table, err := closure.bindings(ctx, g.Index)
	if err != nil {
		return err
	}
	g.RecordExports(table, len(closure.order))
	return nil
}

// Count ambiguity within each lookup space only after convergence.
func (c *exportClosure) bindings(ctx context.Context, index *ir.Index) (map[ir.ExportKey]ir.ExportBinding, error) {
	table := make(map[ir.ExportKey]ir.ExportBinding)
	for _, proof := range c.order {
		f := proof.fact
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b := table[f.key]
		t := ir.BindingTarget{Ref: f.target, Confidence: proof.confidence}
		switch f.kind {
		case exportBoundary:
			b.Boundary |= f.boundary
			if f.boundary == ir.ExportExternal {
				b.External = append(b.External, f.external)
			}
		case exportItem:
			b.Items = append(b.Items, t)
		case exportDeclaration:
			b.Declarations = append(b.Declarations, t)
			if f.space&ir.ValueSpace != 0 {
				b.QueriedValues = append(b.QueriedValues, t)
			}
			if f.space&ir.TypeSpace != 0 {
				b.Types = append(b.Types, t)
			}
		case exportValue:
			b.Values = append(b.Values, t)
		}
		table[f.key] = b
	}
	for k, b := range table {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b.Items = index.ConstrainAmbiguous(b.Items)
		b.Types = index.ConstrainAmbiguous(b.Types)
		b.QueriedValues = index.ConstrainAmbiguous(b.QueriedValues)
		b.Declarations = index.ConstrainAmbiguous(b.Declarations)
		b.Values = index.ConstrainAmbiguous(b.Values)
		table[k] = b
	}
	return table, nil
}
