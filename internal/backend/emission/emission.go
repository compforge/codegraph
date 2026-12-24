// Package emission builds public graph values from a selected semantic index.
package emission

import (
	"context"
	"fmt"
	"path"

	"github.com/compforge/codegraph/internal/backend/selection"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// emitter owns public object registration and publication budgets.
// +spec=Only selected entities are materialized; every relation has published endpoints.
// +link=component://docs/build.md
type emitter struct {
	selected selection.Result
	index    *ir.Index
	files    map[string]ir.Facts
	opts     Options

	ids                  map[ir.Ref]string
	nodes                map[string]pkg.Node
	relations            map[string]pkg.Relation
	evidence, references int
	diagnostics          []pkg.Diagnostic
	stage                string
}

// Options supplies publication limits and document metadata from the caller.
type Options struct {
	MaxNodes, MaxRelations, MaxEvidence int
	NodeCapacity, RelationCapacity      int
	Language                            func(string) string
	DocumentTags                        func(string, ir.Facts) []pkg.Tag
	DirectoryTags                       func(string) []pkg.Tag
}

// Output owns public values ready for indexing by the graph store.
type Output struct {
	Nodes       map[string]pkg.Node
	Relations   map[string]pkg.Relation
	Diagnostics []pkg.Diagnostic
	References  int
}

// Emit materializes a selection without mutating the semantic index.
func Emit(ctx context.Context, index *ir.Index, selected selection.Result, opts Options, failures map[string]pkg.Diagnostic) (Output, error) {
	a := &emitter{
		selected: selected, stage: "publication", index: index, files: index.Files, opts: opts,
		ids:       map[ir.Ref]string{},
		nodes:     make(map[string]pkg.Node, opts.NodeCapacity),
		relations: make(map[string]pkg.Relation, opts.RelationCapacity),
	}
	for ref := range selected.Refs() {
		if err := ctx.Err(); err != nil {
			return Output{}, err
		}
		e := index.Entities[ref]
		switch {
		case ref.IsDocument():
			a.ids[ref] = DocumentID(ref.Path)
		case ref.IsDeclaration():
			a.ids[ref] = DeclarationID(ref.Path, pkg.NodeKind(e.Kind), e.QualifiedName, e.Location.Start)
		default:
			a.ids[ref] = "node:" + Identity(ref.SyntheticKey())
		}
	}
	if err := a.emit(ctx, failures); err != nil {
		return Output{}, err
	}
	return Output{Nodes: a.nodes, Relations: a.relations, Diagnostics: a.diagnostics, References: a.references}, nil
}

func (a *emitter) addNode(n pkg.Node) error {
	if !n.Kind.IsPublic() {
		return fmt.Errorf("cannot publish internal node kind %q", n.Kind)
	}
	if _, exists := a.nodes[n.ID]; !exists && len(a.nodes) >= a.opts.MaxNodes {
		return &pkg.BuildBudgetError{Stage: a.stage, Resource: "MaxNodes", Used: len(a.nodes), Adding: 1, Limit: a.opts.MaxNodes}
	}
	a.nodes[n.ID] = n
	return nil
}
func (a *emitter) addRelation(r pkg.Relation) error {
	if !r.Kind.IsPublic() {
		return fmt.Errorf("cannot publish internal relation kind %q", r.Kind)
	}
	if _, ok := a.nodes[r.Source]; !ok {
		return nil
	}
	if _, ok := a.nodes[r.Target]; !ok {
		return nil
	}
	if r.Kind == pkg.InDirectory {
		r.ID = Identity(r.Source, r.Target, r.Kind)
	} else {
		r.ID = Identity(r.Source, r.Target, r.Kind, r.Location.Path, r.Location.StartByte, r.Location.EndByte)
	}
	if _, exists := a.relations[r.ID]; exists {
		return nil
	}
	if len(a.relations) >= a.opts.MaxRelations {
		return &pkg.BuildBudgetError{Stage: a.stage, Resource: "MaxRelations", Used: len(a.relations), Adding: 1, Limit: a.opts.MaxRelations}
	}
	if len(r.Evidence) > a.opts.MaxEvidence-a.evidence {
		return &pkg.BuildBudgetError{Stage: a.stage, Resource: "MaxEvidence", Used: a.evidence, Adding: len(r.Evidence), Limit: a.opts.MaxEvidence}
	}
	a.relations[r.ID] = r
	a.evidence += len(r.Evidence)
	return nil
}
func (a *emitter) relation(e ir.Edge) pkg.Relation {
	loc := Location(a.files[e.Path], e.Span)
	r := pkg.Relation{Source: a.ids[e.Source], Target: a.ids[e.Target], Kind: e.Kind, Confidence: pkg.Confidence(e.Confidence), Location: loc}
	for _, proof := range e.Evidence {
		evidence := pkg.Evidence{Basis: proof.Basis, Confidence: pkg.Confidence(proof.Confidence)}
		if proof.Location != nil {
			evidence.Location = LocationPtr(a.files[proof.Location.Path], proof.Location.Span)
		}
		r.Evidence = append(r.Evidence, evidence)
	}
	return r
}
func (a *emitter) emit(ctx context.Context, failures map[string]pkg.Diagnostic) error {
	for ref := range a.ids {
		e := a.index.Entities[ref]
		if err := ctx.Err(); err != nil {
			return err
		}
		id := a.ids[ref]
		n := pkg.Node{ID: id, Kind: pkg.NodeKind(e.Kind), Entrypoint: e.Entrypoint, Name: e.Name, QualifiedName: e.QualifiedName, Language: e.Language}
		if e.Binding != nil {
			b := pkg.ModuleBinding(*e.Binding)
			n.Binding = &b
		}
		if ref.IsDocument() {
			n.Gitlink = a.files[ref.Path].Gitlink
			n.Symlink = a.files[ref.Path].Symlink
			if n.Language == "" && n.Gitlink == "" && n.Symlink == "" {
				n.Language = a.opts.Language(ref.Path)
			}
			n.Manifest = Manifest(a.files[ref.Path])
		}
		if e.Location != nil {
			f := a.files[e.Location.Path]
			n.Location = LocationPtr(f, e.Location.Span)
			n.Documentation = Documentation(f, e.Documentation)
			for _, m := range e.Comments {
				n.Markers = append(n.Markers, pkg.Marker{Kind: pkg.MarkerKind(m.Kind), Text: m.Text, Location: Location(f, m.Span)})
			}
		}
		if e.SignatureLocation != nil {
			f := a.files[e.SignatureLocation.Path]
			span := e.SignatureLocation.Span
			n.Signature = string(f.Source[span.Start:span.End])
			n.SignatureLocation = LocationPtr(f, span)
		}
		if e.NameLocation != nil {
			n.NameLocation = LocationPtr(a.files[e.NameLocation.Path], e.NameLocation.Span)
		}
		if err := a.addNode(n); err != nil {
			return err
		}
	}

	for _, d := range failures {
		if d.Code == "parse_error" && a.selected.Permits(pkg.DocumentNodeKind) {
			loc := d.Location
			if err := a.addNode(pkg.Node{ID: DocumentID(loc.Path), Kind: pkg.DocumentNodeKind, Name: path.Base(loc.Path), Language: a.opts.Language(loc.Path), Location: &loc}); err != nil {
				return err
			}
		}
	}
	for _, e := range a.index.Edges {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Decorator occurrences own the public decorates relation, as in the full graph.
		if e.Kind == pkg.Decorates {
			continue
		}
		if e.Kind.IsDependency() {
			e.Source = a.selected.Source(e.Source)
		}
		if _, ok := a.ids[e.Source]; !ok {
			continue
		}
		if _, ok := a.ids[e.Target]; !ok {
			continue
		}
		if err := a.addRelation(a.relation(e)); err != nil {
			return err
		}
	}
	if err := a.publishDocumentStructure(ctx, failures); err != nil {
		return err
	}
	return a.publishReferences(ctx)
}
