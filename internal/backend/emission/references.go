package emission

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// publishReferences projects role-specific occurrences and their canonical evidence.
// +spec=Unpublished owners and import items do not change occurrence identity or binding.
func (a *emitter) publishReferences(ctx context.Context) error {
	wanted := false
	for _, kind := range []pkg.NodeKind{pkg.CallSite, pkg.ReadSite, pkg.WriteSite, pkg.TypeUse, pkg.CaptureSite, pkg.ResourceUse, pkg.DecoratorUse} {
		if a.selected.Permits(kind) {
			wanted = true
			break
		}
	}
	if !wanted {
		return nil
	}
	a.stage = "source-use"
	ids, nodes := a.ids, a.nodes
	addRelation := a.addRelation
	publish := func(f ir.SourceFile, use ir.Site) error {
		kind, owner := use.Kind, use.Owner
		name, receiver, span := use.Name, use.Receiver, use.Span
		if err := ctx.Err(); err != nil {
			return err
		}
		nodeKind := kind.OccurrenceKind()
		if nodeKind == "" || !a.selected.Permits(nodeKind) {
			return nil
		}
		// Source identity depends on this occurrence, never on available targets
		// or precision, so supplementing documents does not rename existing uses.
		var resource *pkg.ResourceReference
		if kind == pkg.UsesResource {
			r := use.Resource
			resource = &pkg.ResourceReference{Expression: r.Expression, Path: r.Path}
		}
		id := identity.OccurrenceKey{
			Path: f.Path, Kind: nodeKind, Role: kind, Start: span.Start, End: span.End,
			Name: name, Receiver: receiver,
		}.ID()
		if _, exists := nodes[id]; exists {
			return nil
		}

		ownerRef := ir.SourceRef(f.Path, owner)
		parent := ids[a.selected.Source(ownerRef)]
		if !a.index.HasEntity(ownerRef) {
			return fmt.Errorf("unpublished source-use owner: %s at %d", f.Path, span.Start)
		}
		loc := Location(f, span)
		if err := a.addNode(pkg.Node{ID: id, Kind: nodeKind, ReferenceKind: pkg.ReferenceKind(kind), Name: name, Receiver: receiver, Resource: resource, Language: f.Language, Location: &loc}); err != nil {
			return err
		}
		a.references++
		if err := addRelation(pkg.Relation{Source: id, Target: parent, Kind: pkg.OccursIn, Location: loc,
			Confidence: pkg.Exact, Evidence: a.singleProof("source_occurrence", pkg.Exact)}); err != nil {
			return err
		}
		if decorated := use.Decorated; kind == pkg.Decorates && decorated >= 0 {
			if err := addRelation(pkg.Relation{Source: id, Target: ids[ir.DeclarationRef(f.Path, decorated)], Kind: pkg.Decorates, Location: loc, Confidence: pkg.Exact, Evidence: a.singleProof("source_modifier", pkg.Exact)}); err != nil {
				return err
			}
		}
		if use.Direct != nil {
			target := ids[*use.Direct]
			return addRelation(pkg.Relation{Source: id, Target: target, Kind: pkg.BindsTo, Location: loc, Confidence: pkg.Exact, Evidence: a.singleProof("local_import_binding", pkg.Exact)})
		}
		for _, edgeID := range use.Edges {
			binding := a.index.Edge(edgeID)
			// Derive both graph views from the same resolver output. This is a
			// projection of evidence, never an independent name-based resolution.
			relation := a.relation(binding)
			relation.Source, relation.Kind = id, pkg.BindsTo
			if err := addRelation(relation); err != nil {
				return err
			}
		}
		return nil
	}
	for _, path := range slices.Sorted(a.index.Paths()) {
		f := a.index.File(path)
		for use := range a.index.Occurrences(path) {
			if err := publish(f, use); err != nil {
				return err
			}
		}
	}
	return nil
}
