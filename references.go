package codegraph

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/semantic"
)

// publishReferences projects role-specific occurrences and their canonical evidence.
// +spec=Unpublished owners and import items do not change occurrence identity or binding.
func (a *graphAssembler) publishReferences(ctx context.Context) error {
	wanted := false
	for _, kind := range []NodeKind{CallSite, ReadSite, WriteSite, TypeUse, CaptureSite, ResourceUse, DecoratorUse} {
		if permits(a.opts.Admission, kind) {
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
	publish := func(f semantic.Facts, use semantic.Occurrence) error {
		kind, owner := use.Kind, use.Owner
		name, receiver, span := use.Syntax(f)
		if err := ctx.Err(); err != nil {
			return err
		}
		nodeKind := kind.OccurrenceKind()
		if nodeKind == "" || !permits(a.opts.Admission, nodeKind) {
			return nil
		}
		// Source identity depends on this occurrence, never on available targets
		// or precision, so supplementing documents does not rename existing uses.
		role := string(kind)
		var resource *ResourceReference
		if kind == UsesResource {
			r := f.ResourceReferences[use.Ordinal]
			resource = &ResourceReference{Expression: r.Expression, Path: r.Path}
			role = "resource"
		}
		id := "node:" + identity(f.Path, nodeKind, role, span.Start, span.End, name, receiver)
		if _, exists := nodes[id]; exists {
			return nil
		}

		ownerRef := semantic.SourceRef(f.Path, owner)
		parent := ids[a.owners.source(ownerRef)]
		if _, exists := a.index.Entities[ownerRef]; !exists {
			return fmt.Errorf("unpublished source-use owner: %s at %d", f.Path, span.Start)
		}
		loc := location(f, span)
		if err := a.addNode(Node{ID: id, Kind: nodeKind, ReferenceKind: ReferenceKind(kind), Name: name, Receiver: receiver, Resource: resource, Language: f.Language, Location: &loc}); err != nil {
			return err
		}
		a.references++
		if err := addRelation(Relation{Source: id, Target: parent, Kind: OccursIn, Location: loc,
			Confidence: Exact, Evidence: []Evidence{{Basis: "source_occurrence", Confidence: Exact}}}); err != nil {
			return err
		}
		if decorated := use.Decorated; kind == Decorates && decorated >= 0 {
			if err := addRelation(Relation{Source: id, Target: ids[semantic.DeclarationRef(f.Path, decorated)], Kind: Decorates, Location: loc, Confidence: Exact, Evidence: []Evidence{{Basis: "source_modifier", Confidence: Exact}}}); err != nil {
				return err
			}
		}
		if use.Direct != nil {
			target := ids[*use.Direct]
			return addRelation(Relation{Source: id, Target: target, Kind: BindsTo, Location: loc, Confidence: Exact, Evidence: []Evidence{{Basis: "local_import_binding", Confidence: Exact}}})
		}
		for _, edgeID := range use.Edges {
			binding := a.index.Edges[edgeID]
			// Derive both graph views from the same resolver output. This is a
			// projection of evidence, never an independent name-based resolution.
			relation := a.relation(binding)
			relation.ID = ""
			relation.Source, relation.Kind = id, BindsTo
			if err := addRelation(relation); err != nil {
				return err
			}
		}
		return nil
	}
	for _, path := range sortedFiles(files) {
		for _, use := range a.index.Occurrences[path] {
			if err := publish(files[path], use); err != nil {
				return err
			}
		}
	}
	return nil
}
