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
)

// Policy controls graph membership after semantic analysis.
type Policy struct {
	NodeKinds                []pkg.NodeKind
	GlobalVariablesOnly      bool
	IncludeDependencyBridges bool
}

// Result preserves both membership and effective dependency owners for emission.
type Result struct {
	Report   pkg.SelectionReport
	selected selection
	owners   dependencyOwners
	policy   Policy
}

func (r Result) Refs() iter.Seq[ir.Ref]         { return maps.Keys(r.selected) }
func (r Result) Source(ref ir.Ref) ir.Ref       { return r.owners.source(ref) }
func (r Result) Permits(kind pkg.NodeKind) bool { return r.policy.Permits(kind) }

// Select computes the visible entities and dependency owners for this build.
func Select(ctx context.Context, index *ir.Index, policy Policy, limit int) (Result, error) {
	started := time.Now()
	selector := entitySelector{index: index, policy: policy, limit: limit}
	selected, err := selector.collect(ctx)
	if err != nil {
		return Result{}, err
	}
	report := pkg.SelectionReport{Steps: selector.steps, Duration: time.Since(started)}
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
	return Result{Report: report, selected: selected, owners: selector.owners, policy: policy}, nil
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
	index        *ir.Index
	policy       Policy
	selected     selection
	local        map[ir.Ref]bool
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
	s.local = map[ir.Ref]bool{}
	if s.policy.GlobalVariablesOnly || s.policy.IncludeDependencyBridges {
		for name, f := range s.index.Files {
			scopes := map[int]int{}
			if f.Lexical != nil {
				for _, b := range f.Lexical.Bindings {
					if _, ok := scopes[b.Target]; !ok {
						scopes[b.Target] = b.Scope
					}
				}
			}
			for i, d := range f.Declarations {
				if err := s.step(ctx); err != nil {
					return nil, err
				}
				kind := pkg.NodeKind(ir.ConcreteKind(d.Kind))
				if (kind == pkg.Variable || kind == pkg.Constant) && !d.Callable && !globalDeclaration(f, i, scopes) {
					s.local[ir.DeclarationRef(name, i)] = true
				}
			}
		}
	}
	for ref, e := range s.index.Entities {
		if err := s.step(ctx); err != nil {
			return nil, err
		}
		if !s.policy.Permits(pkg.NodeKind(e.Kind)) || (s.policy.GlobalVariablesOnly && s.local[ref]) {
			continue
		}
		reason := coreSelection
		switch pkg.NodeKind(e.Kind) {
		case pkg.DocumentNodeKind, pkg.Module, pkg.Package, pkg.Namespace, pkg.Import, pkg.Export, pkg.CallSite, pkg.ReadSite, pkg.WriteSite, pkg.TypeUse, pkg.CaptureSite, pkg.ResourceUse, pkg.DecoratorUse:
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
	for id, n := range s.index.Entities {
		if _, ok := s.selected[id]; ok {
			switch pkg.NodeKind(n.Kind) {
			case pkg.DocumentNodeKind, pkg.DirectoryNodeKind, pkg.Module, pkg.Package, pkg.Namespace, pkg.Import, pkg.Export, pkg.CallSite, pkg.ReadSite, pkg.WriteSite, pkg.TypeUse, pkg.CaptureSite, pkg.ResourceUse, pkg.DecoratorUse:
			default:
				anchors[id] = true
			}
		} else if n.Kind == pkg.Property && id.IsDeclaration() && s.policy.Permits(pkg.Function) && s.index.Files[id.Path].Declarations[id.Declaration].Callable {
			// Function-valued properties own their bodies even when their
			// containing object or its local initializer is omitted.
			s.selected[id] = bridgeSelection
			anchors[id] = true
		} else if s.local[id] || pkg.NodeKind(n.Kind) == pkg.Field || pkg.NodeKind(n.Kind) == pkg.Property {
			candidates[id] = true
		}
	}
	// Local initializers execute inside their nearest callable. Keep captured
	// bindings distinct because another callable depends on their identity.
	if s.policy.GlobalVariablesOnly {
		s.owners = dependencyOwners{}
		for ref := range s.local {
			if err := s.step(ctx); err != nil {
				return err
			}
			decls := s.index.Files[ref.Path].Declarations
			parent := decls[ref.Declaration].Parent
			if parent < 0 {
				continue
			}
			owner := ir.DeclarationRef(ref.Path, parent)
			if !anchors[owner] {
				continue
			}
			d := decls[parent]
			if d.IsCallable() {
				s.owners[ref] = owner
			}
		}
	}
	// A resource Document is a dependency endpoint for a local resource initializer.
	// Other document context remains outside dependency bridge admission.
	for _, edge := range s.index.Edges {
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
	for ref := range s.owners {
		delete(candidates, ref)
	}
	forward, backward := map[ir.Ref][]ir.Ref{}, map[ir.Ref][]ir.Ref{}
	for _, r := range s.index.Edges {
		if err := s.step(ctx); err != nil {
			return err
		}
		if r.Kind.IsDependency() {
			r.Source = s.owners.source(r.Source)
			s.retainCrossDocumentUse(r.Source, r.Target, candidates)
		}
		// +spec=A directly used member is an impact endpoint even when its type has no outgoing dependency.
		if anchors[r.Source] && candidates[r.Target] {
			kind := s.index.Entities[r.Target].Kind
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

func globalDeclaration(f ir.Facts, i int, scopes map[int]int) bool {
	d := f.Declarations[i]
	// Lexical bindings handle anonymous function bodies and block-scoped variables,
	// neither of which necessarily has a declaration node as its parent.
	if scopeIndex, ok := scopes[i]; ok {
		scope := f.Lexical.Scopes[scopeIndex]
		if scope.Kind == "module" || scope.Kind == "namespace" {
			return true
		}
		// A namespace body has its own lexical block; nested blocks do not.
		return scope.Kind == "block" && scope.Parent >= 0 && f.Lexical.Scopes[scope.Parent].Kind == "namespace"
	}
	for parent := d.Parent; parent >= 0; parent = f.Declarations[parent].Parent {
		switch f.Declarations[parent].Kind {
		case "module", "namespace":
		default:
			return false
		}
	}
	return true
}
