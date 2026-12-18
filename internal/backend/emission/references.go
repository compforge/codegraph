package emission

import (
	"context"
	"fmt"
	"maps"
	"slices"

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
	files, ids, nodes := a.files, a.ids, a.nodes
	addRelation := a.addRelation
	publish := func(f ir.Facts, use ir.Occurrence) error {
		kind, owner := use.Kind, use.Owner
		name, receiver, span := use.Syntax(f)
		if err := ctx.Err(); err != nil {
			return err
		}
		nodeKind := kind.OccurrenceKind()
		if nodeKind == "" || !a.selected.Permits(nodeKind) {
			return nil
		}
		// Source identity depends on this occurrence, never on available targets
		// or precision, so supplementing documents does not rename existing uses.
		role := string(kind)
		var resource *pkg.ResourceReference
		if kind == pkg.UsesResource {
			r := f.ResourceReferences[use.Ordinal]
			resource = &pkg.ResourceReference{Expression: r.Expression, Path: r.Path}
			role = "resource"
		}
		id := "node:" + Identity(f.Path, nodeKind, role, span.Start, span.End, name, receiver)
		if _, exists := nodes[id]; exists {
			return nil
		}

		ownerRef := ir.SourceRef(f.Path, owner)
		parent := ids[a.selected.Source(ownerRef)]
		if _, exists := a.index.Entities[ownerRef]; !exists {
			return fmt.Errorf("unpublished source-use owner: %s at %d", f.Path, span.Start)
		}
		loc := Location(f, span)
		if err := a.addNode(pkg.Node{ID: id, Kind: nodeKind, ReferenceKind: pkg.ReferenceKind(kind), Name: name, Receiver: receiver, Resource: resource, Language: f.Language, Location: &loc}); err != nil {
			return err
		}
		a.references++
		if err := addRelation(pkg.Relation{Source: id, Target: parent, Kind: pkg.OccursIn, Location: loc,
			Confidence: pkg.Exact, Evidence: []pkg.Evidence{{Basis: "source_occurrence", Confidence: pkg.Exact}}}); err != nil {
			return err
		}
		if decorated := use.Decorated; kind == pkg.Decorates && decorated >= 0 {
			if err := addRelation(pkg.Relation{Source: id, Target: ids[ir.DeclarationRef(f.Path, decorated)], Kind: pkg.Decorates, Location: loc, Confidence: pkg.Exact, Evidence: []pkg.Evidence{{Basis: "source_modifier", Confidence: pkg.Exact}}}); err != nil {
				return err
			}
		}
		if use.Direct != nil {
			target := ids[*use.Direct]
			return addRelation(pkg.Relation{Source: id, Target: target, Kind: pkg.BindsTo, Location: loc, Confidence: pkg.Exact, Evidence: []pkg.Evidence{{Basis: "local_import_binding", Confidence: pkg.Exact}}})
		}
		for _, edgeID := range use.Edges {
			binding := a.index.Edges[edgeID]
			// Derive both graph views from the same resolver output. This is a
			// projection of evidence, never an independent name-based resolution.
			relation := a.relation(binding)
			relation.ID = ""
			relation.Source, relation.Kind = id, pkg.BindsTo
			if err := addRelation(relation); err != nil {
				return err
			}
		}
		return nil
	}
	for _, path := range slices.Sorted(maps.Keys(files)) {
		for _, use := range a.index.Occurrences[path] {
			if err := publish(files[path], use); err != nil {
				return err
			}
		}
	}
	return nil
}
