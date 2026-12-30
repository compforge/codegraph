// Package selection determines which semantic entities appear in the public graph.
package selection

import (
	"context"
	"iter"
	"maps"
	"slices"
	"time"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/codegraph/pkg/resource"
)

// Policy controls graph membership after semantic analysis.
type Policy struct {
	NodeKinds                []pkg.NodeKind
	GlobalVariablesOnly      bool
	IncludeDependencyBridges bool
}

var (
	_ resource.Analyzer = (*Plan)(nil)
	_ resource.Resource = (*Plan)(nil)
)

// Plan selects graph members and dependency owners for one view and policy.
// Emission borrows its results until Release.
type Plan struct {
	index  ir.EmitIndex
	policy Policy
	limit  int

	Report   analysis.SelectionReport
	selected selection
	owners   dependencyOwners
}

func New(index ir.EmitIndex, policy Policy, limit int) *Plan {
	return &Plan{index: index, policy: policy, limit: limit}
}

func (p *Plan) Refs() iter.Seq[ir.Ref]         { return maps.Keys(p.selected) }
func (p *Plan) Source(ref ir.Ref) ir.Ref       { return p.owners.source(ref) }
func (p *Plan) Permits(kind pkg.NodeKind) bool { return p.policy.Permits(kind) }

func (p *Plan) Analyze(ctx context.Context) error {
	if err := ctx.Err(); err != nil || p.selected != nil {
		return err
	}
	started := time.Now()
	selector := entitySelector{index: p.index, policy: p.policy, limit: p.limit}
	selected, err := selector.collect(ctx)
	if err != nil {
		return err
	}
	report := analysis.SelectionReport{Steps: selector.steps, Duration: time.Since(started)}
	for _, reason := range selected {
		switch reason {
		case coreSelection:
			report.Core++
		case bridgeSelection:
			report.Bridges++
		case contextSelection:
			report.Context++
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.selected, p.owners, p.Report = selected, selector.owners, report
	return nil
}

func (p *Plan) Release() {
	p.selected, p.owners, p.Report = nil, nil, analysis.SelectionReport{}
}

type selectionReason uint8

const (
	coreSelection selectionReason = iota
	bridgeSelection
	contextSelection
)

type selection map[ir.Ref]selectionReason

// +spec=An initializer's dependencies retain their original site and target when attributed to its enclosing function.
// +link=component://docs/admission.md
type dependencyOwners map[ir.Ref]ir.Ref

func (owners dependencyOwners) source(ref ir.Ref) ir.Ref {
	if owner, ok := owners[ref]; ok {
		return owner
	}
	return ref
}

// entitySelector selects semantic entities without constructing public Nodes.
type entitySelector struct {
	owners       dependencyOwners
	index        ir.EmitIndex
	policy       Policy
	selected     selection
	steps, limit int
}

func (p Policy) Permits(kind pkg.NodeKind) bool {
	return p.NodeKinds == nil || slices.Contains(p.NodeKinds, kind)
}
func (s *entitySelector) step(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.steps >= s.limit {
		return &pkg.BuildBudgetError{Stage: "selection", Resource: "SelectionSteps", Used: s.steps, Adding: 1, Limit: s.limit}
	}
	s.steps++
	return nil
}
func (s *entitySelector) collect(ctx context.Context) (selection, error) {
	s.selected = selection{}
	checkLocals := s.policy.GlobalVariablesOnly || s.policy.IncludeDependencyBridges
	for ref, e := range s.index.Entities() {
		if err := s.step(ctx); err != nil {
			return nil, err
		}
		// +why=Locality policies charge one step per declaration, including
		// declarations excluded by the kind filter.
		if checkLocals && ref.IsDeclaration() {
			if err := s.step(ctx); err != nil {
				return nil, err
			}
		}
		if !s.policy.Permits(pkg.NodeKind(e.Kind)) || (s.policy.GlobalVariablesOnly && e.Local) {
			continue
		}
		reason := coreSelection
		if kind := pkg.NodeKind(e.Kind); !kind.IsDeclaration() || kind.IsOrganization() {
			reason = contextSelection
		}
		s.selected[ref] = reason
	}
	if s.policy.IncludeDependencyBridges {
		if err := s.bridges(ctx); err != nil {
			return nil, err
		}
	}
	return s.selected, nil
}

// +spec=An existing use between published documents needs both endpoints,
// even when neither endpoint belongs to a path between core declarations.
// +link=component://docs/admission.md
func (s *entitySelector) retainCrossDocumentUse(source, target ir.Ref, candidates map[ir.Ref]bool) {
	if source.Path == target.Path || source.Path == "" || target.Path == "" {
		return
	}
	if !candidates[source] && !candidates[target] {
		return
	}
	_, from := s.selected[ir.DocumentRef(source.Path)]
	_, to := s.selected[ir.DocumentRef(target.Path)]
	if !from || !to {
		return
	}
	// Respect custom kind filters. A bridge cannot resurrect an excluded core
	// declaration, and retaining an endpoint must not make it a new anchor.
	_, hasSource := s.selected[source]
	_, hasTarget := s.selected[target]
	if (!hasSource && !candidates[source]) || (!hasTarget && !candidates[target]) {
		return
	}
	if candidates[source] {
		s.selected[source] = bridgeSelection
	}
	if candidates[target] {
		s.selected[target] = bridgeSelection
	}
}

// +why=Bridge reachability uses the same dependency sources as publication.
// +link=component://docs/admission.md
// bridges retains the existing bounded two-label admission algorithm over Refs.
// Structural ownership can enter a candidate; only dependency edges can leave it.
func (s *entitySelector) bridges(ctx context.Context) error {
	anchors, candidates := map[ir.Ref]bool{}, map[ir.Ref]bool{}
	if s.policy.GlobalVariablesOnly {
		s.owners = dependencyOwners{}
	}
	for id, n := range s.index.Entities() {
		if s.policy.GlobalVariablesOnly && n.Local {
			if err := s.step(ctx); err != nil {
				return err
			}
			if owner, ok := s.index.InitializerOwner(id); ok {
				s.owners[id] = owner
			}
		}
		if _, ok := s.selected[id]; ok {
			switch pkg.NodeKind(n.Kind) {
			case pkg.DocumentNodeKind, pkg.DirectoryNodeKind, pkg.Module, pkg.Package, pkg.Namespace, pkg.Import, pkg.Export, pkg.CallSite, pkg.ReadSite, pkg.WriteSite, pkg.TypeUse, pkg.CaptureSite, pkg.ResourceUse, pkg.DecoratorUse:
			default:
				anchors[id] = true
			}
		} else if n.Kind == pkg.Property && id.IsDeclaration() && s.policy.Permits(pkg.Function) && n.Callable {
			// Function-valued properties own their bodies even when their
			// containing object or its local initializer is omitted.
			s.selected[id] = bridgeSelection
			anchors[id] = true
		} else if n.Local || pkg.NodeKind(n.Kind) == pkg.Field || pkg.NodeKind(n.Kind) == pkg.Property {
			candidates[id] = true
		}
	}
	// A resource Document is a dependency endpoint for a local resource initializer.
	// Other document context remains outside dependency bridge admission.
	for edge := range s.index.Edges() {
		if err := s.step(ctx); err != nil {
			return err
		}
		if edge.Kind == pkg.Captures {
			delete(s.owners, edge.Target)
		}
		if edge.Kind == pkg.UsesResource && edge.Target.IsDocument() {
			if _, kept := s.selected[edge.Target]; kept {
				anchors[edge.Target] = true
			}
		}
	}
	// Anchor membership is complete now. Captures above have already kept
	// their own identities regardless of the order of declaration registration.
	for ref, owner := range s.owners {
		if anchors[owner] {
			delete(candidates, ref)
		} else {
			delete(s.owners, ref)
		}
	}
	forward, backward := map[ir.Ref][]ir.Ref{}, map[ir.Ref][]ir.Ref{}
	for r := range s.index.Edges() {
		if err := s.step(ctx); err != nil {
			return err
		}
		if r.Kind.IsDependency() {
			r.Source = s.owners.source(r.Source)
			s.retainCrossDocumentUse(r.Source, r.Target, candidates)
		}
		// +spec=A directly used member is an impact endpoint even when its type has no outgoing dependency.
		if anchors[r.Source] && candidates[r.Target] {
			kind := s.index.Info(r.Target).Kind
			if r.Kind == pkg.Captures || (r.Kind == pkg.Uses || r.Kind == pkg.Reads || r.Kind == pkg.Writes) && (kind == pkg.Field || kind == pkg.Property) {
				s.selected[r.Target] = bridgeSelection
			}
		}
		if !(anchors[r.Source] || candidates[r.Source]) || !(anchors[r.Target] || candidates[r.Target]) {
			continue
		}
		switch {
		case r.Kind.IsDependency():
		case r.Kind == pkg.Encloses || r.Kind == pkg.Contains:
			if !anchors[r.Source] || !candidates[r.Target] {
				continue
			}
		default:
			continue
		}
		forward[r.Source] = append(forward[r.Source], r.Target)
		backward[r.Target] = append(backward[r.Target], r.Source)
	}
	// Two distinct labels suffice to establish different endpoints. Each candidate
	// propagates at most twice in each direction, including in cyclic graphs.
	reach := func(adjacency map[ir.Ref][]ir.Ref) (map[ir.Ref][]ir.Ref, error) {
		type step struct{ node, anchor ir.Ref }
		labels := map[ir.Ref][]ir.Ref{}
		var queue []step
		add := func(node, anchor ir.Ref) {
			if candidates[node] && len(labels[node]) < 2 && !slices.Contains(labels[node], anchor) {
				labels[node] = append(labels[node], anchor)
				queue = append(queue, step{node, anchor})
			}
		}
		for anchor := range anchors {
			for _, next := range adjacency[anchor] {
				if err := s.step(ctx); err != nil {
					return nil, err
				}
				add(next, anchor)
			}
		}
		for i := 0; i < len(queue); i++ {
			if err := s.step(ctx); err != nil {
				return nil, err
			}
			for _, next := range adjacency[queue[i].node] {
				if err := s.step(ctx); err != nil {
					return nil, err
				}
				add(next, queue[i].anchor)
			}
		}
		return labels, nil
	}
	from, err := reach(forward)
	if err != nil {
		return err
	}
	to, err := reach(backward)
	if err != nil {
		return err
	}
	for id := range candidates {
		for _, source := range from[id] {
			for _, target := range to[id] {
				if source != target {
					s.selected[id] = bridgeSelection
				}
			}
		}
	}
	return nil
}
