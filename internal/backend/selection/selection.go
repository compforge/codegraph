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
	for ref, e := range s.index.NodeInfos() {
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
func (s *entitySelector) retainCrossDocumentUse(source, target ir.Ref, sourceCandidate, targetCandidate bool) {
	if source.Path == target.Path || source.Path == "" || target.Path == "" {
		return
	}
	if !sourceCandidate && !targetCandidate {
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
	if (!hasSource && !sourceCandidate) || (!hasTarget && !targetCandidate) {
		return
	}
	if sourceCandidate {
		s.selected[source] = bridgeSelection
	}
	if targetCandidate {
		s.selected[target] = bridgeSelection
	}
}

// +why=Bridge reachability uses the same dependency sources as publication.
// +link=component://docs/admission.md
// Structural ownership can enter a candidate; only dependency edges can leave it.
func (s *entitySelector) bridges(ctx context.Context) error {
	nodes := make(map[ir.Ref]bridgeNode, len(s.selected))
	if s.policy.GlobalVariablesOnly {
		s.owners = dependencyOwners{}
	}
	for id, n := range s.index.NodeInfos() {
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
				nodes[id] = bridgeNode{role: anchor}
			}
		} else if n.Kind == pkg.Property && id.IsDeclaration() && s.policy.Permits(pkg.Function) && n.Callable {
			// Function-valued properties own their bodies even when their
			// containing object or its local initializer is omitted.
			s.selected[id] = bridgeSelection
			nodes[id] = bridgeNode{role: anchor}
		} else if n.Local || pkg.NodeKind(n.Kind) == pkg.Field || pkg.NodeKind(n.Kind) == pkg.Property {
			nodes[id] = bridgeNode{role: candidate}
		}
	}
	// A resource Document is a dependency endpoint for a local resource initializer.
	// Other document context remains outside dependency bridge admission.
	edgeCapacity := 0
	for edge := range s.index.SourceEdges() {
		if err := s.step(ctx); err != nil {
			return err
		}
		if edge.Kind.IsDependency() || edge.Kind == pkg.Contains || edge.Kind == pkg.Encloses {
			edgeCapacity++
		}
		if edge.Kind == pkg.Captures {
			delete(s.owners, edge.Target)
		}
		if edge.Kind == pkg.UsesResource && edge.Target.IsDocument() {
			if _, kept := s.selected[edge.Target]; kept {
				nodes[edge.Target] = bridgeNode{role: anchor}
			}
		}
	}
	// Anchor membership is complete now. Captures above have already kept
	// their own identities regardless of the order of declaration registration.
	for ref, owner := range s.owners {
		if nodes[owner].role != anchor {
			delete(s.owners, ref)
		} else if nodes[ref].role == candidate {
			delete(nodes, ref)
		}
	}

	// Number anchors first. Retaining a candidate below does not change
	// which nodes can seed a walk.
	anchors, nextCandidate := 0, len(nodes)
	for ref, n := range nodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if n.role == anchor {
			n.id = anchors
			anchors++
		} else {
			nextCandidate--
			n.id = nextCandidate
		}
		nodes[ref] = n
	}
	edges, err := s.projectEdges(ctx, nodes, edgeCapacity)
	if err != nil {
		return err
	}
	if anchors == 0 || len(edges) == 0 {
		return nil
	}
	g := ir.NewAdjacency(len(nodes), edges)
	if err := g.Analyze(ctx); err != nil {
		return err
	}
	defer g.Release()
	from, err := s.reach(ctx, g, anchors, len(nodes)-anchors, false)
	if err != nil {
		return err
	}
	to, err := s.reach(ctx, g, anchors, len(nodes)-anchors, true)
	if err != nil {
		return err
	}
	for ref, node := range nodes {
		if node.role != candidate {
			continue
		}
		i := node.id - anchors
		if from[i].connects(to[i]) {
			s.selected[ref] = bridgeSelection
		}
	}
	return nil
}

func (s *entitySelector) projectEdges(ctx context.Context, nodes map[ir.Ref]bridgeNode, edgeCapacity int) ([]ir.ProjectedEdge, error) {
	edges := make([]ir.ProjectedEdge, 0, edgeCapacity)
	for id := range s.index.EdgeCount() {
		if err := s.step(ctx); err != nil {
			return nil, err
		}
		r := s.index.Edge(id)
		dependency := r.Kind.IsDependency()
		if dependency {
			r.Source = s.owners.source(r.Source)
		} else if r.Kind != pkg.Encloses && r.Kind != pkg.Contains {
			continue
		}
		from, to := nodes[r.Source], nodes[r.Target]
		if dependency {
			s.retainCrossDocumentUse(r.Source, r.Target, from.role == candidate, to.role == candidate)
		}
		if from.role == excluded || to.role == excluded {
			continue
		}
		// +spec=A directly used member is an impact endpoint even when its type has no outgoing dependency.
		entersCandidate := from.role == anchor && to.role == candidate
		if entersCandidate {
			kind := s.index.Info(r.Target).Kind
			if r.Kind == pkg.Captures || (r.Kind == pkg.Uses || r.Kind == pkg.Reads || r.Kind == pkg.Writes) && (kind == pkg.Field || kind == pkg.Property) {
				s.selected[r.Target] = bridgeSelection
			}
		}
		if dependency || entersCandidate {
			edges = append(edges, ir.ProjectedEdge{From: from.id, To: to.id, EdgeID: id})
		}
	}
	return edges, nil
}
