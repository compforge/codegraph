// Package emission builds public graph values from a selected semantic index.
package emission

import (
	"context"
	"fmt"
	"path"

	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/backend/selection"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// emitter owns public object registration and publication budgets.
// +spec=Only selected entities are materialized; every relation has published endpoints.
// +link=component://docs/analysis.md
type emitter struct {
	selected *selection.Plan
	index    ir.EmitIndex

	opts Options

	ids                  map[ir.Ref]string
	nodes                map[string]pkg.Node
	relations            EdgeTable
	parents              map[string]string
	singleProofs         map[pkg.Evidence][]pkg.Evidence
	evidence, references int
	diagnostics          []pkg.Diagnostic
	stage                string
}

// Options supplies publication limits and document metadata from the caller.
type Options struct {
	Subject                             ir.Ref // Optional declaration selected by a call query.
	MaxNodes, MaxRelations, MaxEvidence int
	NodeCapacity, RelationCapacity      int
	Language                            func(string) string
	DocumentTags                        func(string) []pkg.Tag
	DirectoryTags                       func(string) []pkg.Tag
}

// Output owns the immutable records for one publication.
type Output struct {
	SubjectID   string // Empty when the selection omits the subject.
	Nodes       map[string]pkg.Node
	Relations   EdgeTable
	Parents     map[string]string // LocatedIn, keyed by child node ID.
	Diagnostics []pkg.Diagnostic
	References  int
}

// RelationCount includes physical edges even when no query materializes them.
func (o Output) RelationCount() int { return len(o.Relations) + len(o.Parents) }

// Emit materializes a selection without mutating the semantic index.
func Emit(ctx context.Context, index ir.EmitIndex, selected *selection.Plan, opts Options, failures map[string]pkg.Diagnostic) (Output, error) {
	a := &emitter{
		selected: selected, stage: "publication", index: index, opts: opts,
		ids:          map[ir.Ref]string{},
		nodes:        make(map[string]pkg.Node, opts.NodeCapacity),
		relations:    make(EdgeTable, opts.RelationCapacity),
		parents:      make(map[string]string),
		singleProofs: make(map[pkg.Evidence][]pkg.Evidence),
	}
	for ref := range selected.Refs() {
		if err := ctx.Err(); err != nil {
			return Output{}, err
		}
		switch {
		case ref.IsDirectory():
			a.ids[ref] = identity.DirectoryKey(ref.Path).ID()
		case ref.IsDocument():
			a.ids[ref] = identity.DocumentKey(ref.Path).ID()
		case ref.IsDeclaration():
			e := index.Info(ref)
			a.ids[ref] = identity.DeclarationKey{Path: ref.Path, Kind: e.Kind, QualifiedName: e.QualifiedName, Start: e.Start}.ID()
		default:
			a.ids[ref] = identity.SyntheticKey(ref.SyntheticKey()).ID()
		}
	}
	if err := a.emit(ctx, failures); err != nil {
		return Output{}, err
	}
	// +spec=Findings and dependency edges use the same source projection.
	// A declaration omitted by this selection has no public owner ID.
	// +link=component://docs/analysis.md#分析备注
	for finding := range index.Findings() {
		if err := ctx.Err(); err != nil {
			return Output{}, err
		}
		d := findingDiagnostic(index.File(finding.Path), finding)
		if owner := selected.Source(finding.Owner); owner.IsDeclaration() {
			d.OwnerID = a.ids[owner]
		}
		a.diagnostics = append(a.diagnostics, d)
	}
	return Output{
		SubjectID: a.ids[opts.Subject],
		Nodes:     a.nodes, Relations: a.relations, Parents: a.parents,
		Diagnostics: a.diagnostics, References: a.references,
	}, nil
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
	source, ok := a.nodes[r.Source]
	if !ok {
		return nil
	}
	target, ok := a.nodes[r.Target]
	if !ok {
		return nil
	}
	r.ID = identity.RelationKey{
		Source: r.Source, Target: r.Target, Kind: r.Kind,
		Path: r.Location.Path, Start: r.Location.StartByte, End: r.Location.EndByte,
	}.ID()
	if _, exists := a.relations[r.ID]; exists {
		return nil
	}
	if err := a.reserveRelation(len(r.Evidence)); err != nil {
		return err
	}
	a.relations[r.ID] = &Edge{
		Source: source.ID, Target: target.ID, Kind: r.Kind, Confidence: r.Confidence,
		Evidence: r.Evidence, Location: edgeLocation(r.Location, source.Location, target.Location),
	}
	return nil
}

// Charge logical relations and proofs, independent of the storage layout.
func (a *emitter) reserveRelation(proofs int) error {
	if used := len(a.relations) + len(a.parents); used >= a.opts.MaxRelations {
		return &pkg.BuildBudgetError{Stage: a.stage, Resource: "MaxRelations", Used: used, Adding: 1, Limit: a.opts.MaxRelations}
	}
	if proofs > a.opts.MaxEvidence-a.evidence {
		return &pkg.BuildBudgetError{Stage: a.stage, Resource: "MaxEvidence", Used: a.evidence, Adding: proofs, Limit: a.opts.MaxEvidence}
	}
	a.evidence += proofs
	return nil
}

// +spec=Only immutable, unlocated proofs are shared within a publication.
// Capacity one makes appending another proof allocate an independent list.
// +link=component://docs/resource.md#关系存储
func (a *emitter) singleProof(basis string, confidence pkg.Confidence) []pkg.Evidence {
	key := pkg.Evidence{Basis: basis, Confidence: confidence}
	if proofs, ok := a.singleProofs[key]; ok {
		return proofs
	}
	proofs := []pkg.Evidence{key}
	a.singleProofs[key] = proofs
	return proofs
}

func (a *emitter) relation(e ir.EdgeView) pkg.Relation {
	loc := Location(a.index.File(e.Path), e.Span)
	r := pkg.Relation{Source: a.ids[e.Source], Target: a.ids[e.Target], Kind: e.Kind, Confidence: pkg.Confidence(e.Confidence), Location: loc}
	for proof := range e.Evidence() {
		if len(r.Evidence) == 0 && proof.Location == nil {
			r.Evidence = a.singleProof(proof.Basis, proof.Confidence)
			continue
		}
		evidence := pkg.Evidence{Basis: proof.Basis, Confidence: pkg.Confidence(proof.Confidence)}
		if proof.Location != nil {
			evidence.Location = LocationPtr(a.index.File(proof.Location.Path), proof.Location.Span)
		}
		r.Evidence = append(r.Evidence, evidence)
	}
	return r
}
func (a *emitter) emit(ctx context.Context, failures map[string]pkg.Diagnostic) error {
	for ref := range a.ids {
		if ref.IsDirectory() {
			continue // Directories are charged to the directory stage.
		}
		e := a.index.Node(ref)
		if err := ctx.Err(); err != nil {
			return err
		}
		id := a.ids[ref]
		n := pkg.Node{ID: id, Kind: pkg.NodeKind(e.NodeKind), Entrypoint: e.Entrypoint, Name: e.Name, QualifiedName: e.QualifiedName, Language: e.Language}
		if b := e.Binding; b != nil {
			n.Binding = &pkg.ModuleBinding{
				Specifier: b.Specifier, ImportedName: b.ImportedName, LocalName: b.LocalName,
				ExportedName: b.ExportedName, Form: b.Form, TypeOnly: b.TypeOnly,
			}
		}
		if ref.IsDocument() {
			n.Path = ref.Path
			n.Tags = a.opts.DocumentTags(ref.Path)
			f := a.index.File(ref.Path)
			n.Gitlink = f.Gitlink
			n.Symlink = f.Symlink
			if n.Language == "" && n.Gitlink == "" && n.Symlink == "" {
				n.Language = a.opts.Language(ref.Path)
			}
			n.Manifest = Manifest(f)
		}
		if e.Location != nil {
			f := a.index.File(e.Location.Path)
			n.Location = LocationPtr(f, e.Location.Span)
			n.Documentation = Documentation(f, e.Documentation)
			for _, m := range e.Comments {
				n.Markers = append(n.Markers, pkg.Marker{Kind: pkg.MarkerKind(m.Kind), Text: m.Text, Location: Location(f, m.Span)})
			}
		}
		if e.SignatureLocation != nil {
			f := a.index.File(e.SignatureLocation.Path)
			span := e.SignatureLocation.Span
			n.Signature = f.Text(span)
			n.SignatureLocation = LocationPtr(f, span)
		}
		if e.NameLocation != nil {
			n.NameLocation = LocationPtr(a.index.File(e.NameLocation.Path), e.NameLocation.Span)
		}
		if err := a.addNode(n); err != nil {
			return err
		}
	}

	for _, d := range failures {
		if d.Code == "parse_error" && a.selected.Permits(pkg.DocumentNodeKind) {
			loc := d.Location
			if err := a.addNode(pkg.Node{ID: identity.DocumentKey(loc.Path).ID(), Kind: pkg.DocumentNodeKind, Path: loc.Path, Tags: a.opts.DocumentTags(loc.Path), Name: path.Base(loc.Path), Language: a.opts.Language(loc.Path), Location: &loc}); err != nil {
				return err
			}
		}
	}
	for e := range a.index.SourceEdges() {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Decorator occurrences own the public decorates relation, as in the full graph.
		if e.Kind == ir.DecoratorBinding {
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
