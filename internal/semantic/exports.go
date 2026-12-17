package semantic

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis/fixpoint"
)

// ExportKey identifies a public name in one document. An empty name
// represents a wildcard only in a forwarding rule.
type ExportKey struct{ Path, Name string }

// ExportRule contributes a public source item, a local declaration or a
// forwarding route. A named item shadows wildcards even without a target.
type ExportRule struct {
	Key               ExportKey
	Item, Declaration Ref
	Space             BindingSpace
	From              ExportKey
	Confidence        Confidence
	TypeOnly          bool
	Exclude           string // a wildcard can omit a public name
}

// ExportBinding preserves navigation independently of terminal lookup.
// Type queries can inspect values across type-only boundaries. Runtime
// value uses require at least one unrestricted route to the declaration.
type ExportBinding struct {
	Items, Declarations          []BindingTarget
	Types, QueriedValues, Values []BindingTarget
}

func (g *Graph) AddExport(rule ExportRule, limit int) error {
	if g.Remaining(limit) <= 0 {
		return ErrEvidenceLimit
	}
	g.ExportRules = append(g.ExportRules, rule)
	g.proofs++
	return nil
}

type exportKind uint8

const (
	exportItem exportKind = iota
	exportDeclaration
	exportValue
)

type exportFact struct {
	key    ExportKey
	kind   exportKind
	space  BindingSpace
	target Ref
}

type exportProof struct {
	fact       exportFact
	confidence Confidence
}

// First discovery fixes candidate order. A stronger proof updates the same
// task even if the earlier proof has already propagated.
type exportClosure struct {
	byFact map[exportFact]*fixpoint.Task[exportProof]
	order  []*exportProof
	work   fixpoint.Worklist[exportProof]
	limit  int
}

func (c *exportClosure) offer(f exportFact, confidence Confidence) error {
	t := c.byFact[f]
	if t == nil {
		if len(c.order) >= c.limit {
			return ErrEvidenceLimit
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
// +link=component://docs/compiler.md
func (g *Graph) LinkExports(ctx context.Context, limit int) error {
	if len(g.ExportRules) == 0 {
		return ctx.Err()
	}
	explicit := map[ExportKey]bool{}
	routes := map[ExportKey][]ExportRule{}
	closure := exportClosure{byFact: make(map[exportFact]*fixpoint.Task[exportProof]), limit: g.Remaining(limit)}
	for _, r := range g.ExportRules {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.Key.Name != "" {
			explicit[r.Key] = true
		}
		if r.From.Path != "" {
			routes[r.From] = append(routes[r.From], r)
		}
		if r.Item != (Ref{}) {
			if err := closure.offer(exportFact{key: r.Key, kind: exportItem, target: r.Item}, Exact); err != nil {
				return err
			}
		}
		if r.Declaration != (Ref{}) {
			if err := closure.offer(exportFact{key: r.Key, kind: exportDeclaration, target: r.Declaration, space: r.Space}, Exact); err != nil {
				return err
			}
			if !r.TypeOnly && r.Space&ValueSpace != 0 {
				if err := closure.offer(exportFact{key: r.Key, kind: exportValue, target: r.Declaration}, Exact); err != nil {
					return err
				}
			}
		}
	}
	err := closure.work.Solve(ctx, func(t *fixpoint.Task[exportProof]) error {
		f := t.State.fact
		// Named re-exports have their own navigation node. A wildcard
		// forwards the source item itself unless a local export wins.
		for _, source := range []ExportKey{f.key, {Path: f.key.Path}} {
			for _, r := range routes[source] {
				if err := ctx.Err(); err != nil {
					return err
				}
				if f.kind == exportValue && r.TypeOnly {
					continue
				}
				dest := r.Key
				if source.Name == "" {
					dest.Name = f.key.Name
					if dest.Name == r.Exclude || explicit[dest] {
						continue
					}
				} else if f.kind == exportItem {
					continue
				}
				next := f
				next.key = dest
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
	table, err := closure.bindings(ctx)
	if err != nil {
		return err
	}
	g.proofs += len(closure.order)
	g.Index.Exports = table
	return nil
}

// Count ambiguity within each lookup space only after convergence.
func (c *exportClosure) bindings(ctx context.Context) (map[ExportKey]ExportBinding, error) {
	table := make(map[ExportKey]ExportBinding)
	for _, proof := range c.order {
		f := proof.fact
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b := table[f.key]
		t := BindingTarget{Ref: f.target, Confidence: proof.confidence}
		switch f.kind {
		case exportItem:
			b.Items = append(b.Items, t)
		case exportDeclaration:
			b.Declarations = append(b.Declarations, t)
			if f.space&ValueSpace != 0 {
				b.QueriedValues = append(b.QueriedValues, t)
			}
			if f.space&TypeSpace != 0 {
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
		b.Items = constrainAmbiguous(b.Items)
		b.Types = constrainAmbiguous(b.Types)
		b.QueriedValues = constrainAmbiguous(b.QueriedValues)
		b.Declarations = constrainAmbiguous(b.Declarations)
		b.Values = constrainAmbiguous(b.Values)
		table[k] = b
	}
	return table, nil
}
