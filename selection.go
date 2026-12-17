package codegraph

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/semantic"
)

type selectionReason uint8

const (
	coreSelection selectionReason = iota
	bridgeSelection
	contextSelection
)

type selection map[semantic.Ref]selectionReason

// +spec=An initializer's dependencies retain their original site and target when attributed to its enclosing function.
// +link=component://docs/admission.md
type dependencyOwners map[semantic.Ref]semantic.Ref

func (owners dependencyOwners) source(ref semantic.Ref) semantic.Ref {
	if owner, ok := owners[ref]; ok {
		return owner
	}
	return ref
}

// entitySelector selects semantic entities without constructing public Nodes.
type entitySelector struct {
	owners       dependencyOwners
	index        *semantic.Index
	policy       *AdmissionPolicy
	selected     selection
	local        map[semantic.Ref]bool
	steps, limit int
}

func permits(p *AdmissionPolicy, kind NodeKind) bool {
	return p == nil || p.NodeKinds == nil || slices.Contains(p.NodeKinds, kind)
}
func (s *entitySelector) step(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.steps >= s.limit {
		return &BuildBudgetError{Stage: "selection", Resource: "SelectionSteps", Used: s.steps, Adding: 1, Limit: s.limit}
	}
	s.steps++
	return nil
}
func (s *entitySelector) Select(ctx context.Context) (selection, error) {
	s.selected = selection{}
	s.local = map[semantic.Ref]bool{}
	if s.policy != nil && (s.policy.GlobalVariablesOnly || s.policy.IncludeDependencyBridges) {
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
				kind := NodeKind(semantic.ConcreteKind(d.Kind))
				if (kind == Variable || kind == Constant) && !d.Callable && !globalDeclaration(f, i, scopes) {
					s.local[semantic.DeclarationRef(name, i)] = true
				}
			}
		}
	}
	for ref, e := range s.index.Entities {
		if err := s.step(ctx); err != nil {
			return nil, err
		}
		if !permits(s.policy, NodeKind(e.Kind)) || (s.policy != nil && s.policy.GlobalVariablesOnly && s.local[ref]) {
			continue
		}
		reason := coreSelection
		switch NodeKind(e.Kind) {
		case DocumentNodeKind, Module, Package, Namespace, Import, Export, CallSite, ReadSite, WriteSite, TypeUse, CaptureSite, ResourceUse, DecoratorUse:
			reason = contextSelection
		}
		s.selected[ref] = reason
	}
	if s.policy != nil && s.policy.IncludeDependencyBridges {
		if err := s.bridges(ctx); err != nil {
			return nil, err
		}
	}
	return s.selected, nil
}

// +spec=An existing use between published documents needs both endpoints,
// even when neither endpoint belongs to a path between core declarations.
// +link=component://docs/admission.md
func (s *entitySelector) retainCrossDocumentUse(source, target semantic.Ref, candidates map[semantic.Ref]bool) {
	if source.Path == target.Path || source.Path == "" || target.Path == "" {
		return
	}
	if !candidates[source] && !candidates[target] {
		return
	}
	_, from := s.selected[semantic.DocumentRef(source.Path)]
	_, to := s.selected[semantic.DocumentRef(target.Path)]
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
	anchors, candidates := map[semantic.Ref]bool{}, map[semantic.Ref]bool{}
	for id, n := range s.index.Entities {
		if _, ok := s.selected[id]; ok {
			switch NodeKind(n.Kind) {
			case DocumentNodeKind, DirectoryNodeKind, Module, Package, Namespace, Import, Export, CallSite, ReadSite, WriteSite, TypeUse, CaptureSite, ResourceUse, DecoratorUse:
			default:
				anchors[id] = true
			}
		} else if n.Kind == Property && permits(s.policy, Function) && s.index.Files[id.Path].Declarations[id.Declaration].Callable {
			// Function-valued properties own their bodies even when their
			// containing object or its local initializer is omitted.
			s.selected[id] = bridgeSelection
			anchors[id] = true
		} else if s.local[id] || NodeKind(n.Kind) == Field || NodeKind(n.Kind) == Property {
			candidates[id] = true
		}
	}
	// Local initializers execute inside their nearest callable. Keep captured
	// bindings distinct because another callable depends on their identity.
	if s.policy != nil && s.policy.GlobalVariablesOnly {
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
			owner := semantic.DeclarationRef(ref.Path, parent)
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
		if edge.Kind == Captures {
			delete(s.owners, edge.Target)
		}
		if edge.Kind == UsesResource && edge.Target.IsDocument() {
			if _, kept := s.selected[edge.Target]; kept {
				anchors[edge.Target] = true
			}
		}
	}
	for ref := range s.owners {
		delete(candidates, ref)
	}
	forward, backward := map[semantic.Ref][]semantic.Ref{}, map[semantic.Ref][]semantic.Ref{}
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
			if r.Kind == Captures || (r.Kind == Uses || r.Kind == Reads || r.Kind == Writes) && (kind == Field || kind == Property) {
				s.selected[r.Target] = bridgeSelection
			}
		}
		if !(anchors[r.Source] || candidates[r.Source]) || !(anchors[r.Target] || candidates[r.Target]) {
			continue
		}
		switch {
		case r.Kind.IsDependency():
		case r.Kind == Encloses || r.Kind == Contains:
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
	reach := func(adjacency map[semantic.Ref][]semantic.Ref) (map[semantic.Ref][]semantic.Ref, error) {
		type step struct{ node, anchor semantic.Ref }
		labels := map[semantic.Ref][]semantic.Ref{}
		var queue []step
		add := func(node, anchor semantic.Ref) {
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
