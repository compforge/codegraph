package ir

import (
	"context"
	"encoding/gob"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// Keep the syntax needed by shared dependency passes and View. Store each table in its
// original order so omitted uses never renumber the retained ones.
// +link=component://docs/ir/README.md#跨进程复用
type fileRecord struct {
	Imports                          []ModuleResolution
	Path, Language, Gitlink, Symlink string
	Source                           []byte
	Manifest                         *Manifest
	Declarations                     []declarationRecord
	DeclarationGroups                [][]int
	Calls, References, TypeRelations []syntaxRecord
	ResourceReferences               []ResourceReference
	Uses                             []Use
	Occurrences                      []Occurrence
}

// graphRecord preserves semantic facts shared by checkpoints and completed
// artifacts. Only a completed graph contains navigation occurrences.
type graphRecord struct {
	Files            []fileRecord
	Nodes            []Node
	Edges            []Edge
	Bindings         []ReferenceBinding
	RecordedFindings []Finding
}

func (v View) fileRecord(path string) fileRecord {
	f := v.files[path]
	return fileRecord{
		Imports: v.imports[path], Path: path, Language: f.Language, Gitlink: f.Gitlink, Symlink: f.Symlink, Source: f.source, Manifest: f.manifest,
		DeclarationGroups: v.declarationGroups[path], ResourceReferences: f.resources, Uses: v.uses[path], Occurrences: v.occurrences[path],
		Declarations: f.declarations, Calls: f.calls, References: f.references, TypeRelations: f.typeRelations,
	}
}

// Encode writes the completed semantic graph for the backend.
func (v View) Encode(ctx context.Context, enc *gob.Encoder) error {
	return encodeGraph(ctx, enc, v)
}

// Encode only durable facts. Adapters and runtime indexes stay in memory.
func encodeGraph(ctx context.Context, enc *gob.Encoder, v View) error {
	data := graphRecord{Edges: v.edges, Bindings: v.bindings, RecordedFindings: v.recordedFindings}
	for path := range v.Paths() {
		if err := ctx.Err(); err != nil {
			return err
		}
		data.Files = append(data.Files, v.fileRecord(path))
	}
	data.Nodes = slices.Collect(maps.Values(v.nodes))
	if err := enc.Encode(&data); err != nil {
		return fmt.Errorf("encode semantic IR: %w", err)
	}
	return ctx.Err()
}

func (r *fileRecord) facts() (Facts, error) {
	if (r.Symlink != "" || r.Gitlink != "") && len(r.Source) != 0 {
		return Facts{}, fmt.Errorf("link with source content")
	}
	f := Facts{
		Path: r.Path, Language: r.Language, Gitlink: r.Gitlink, Symlink: r.Symlink,
		Source: r.Source, LineStarts: LineStarts(r.Source), Manifest: r.Manifest,
		DeclarationGroups: r.DeclarationGroups, ResourceReferences: r.ResourceReferences,
	}
	for _, table := range [][]syntaxRecord{r.Calls, r.References, r.TypeRelations} {
		for i, entry := range table {
			if !inSource(entry.Span, r.Source) {
				return Facts{}, fmt.Errorf("invalid syntax location %d", i)
			}
		}
	}
	for i, d := range r.Declarations {
		if d.Parent < -1 || d.Parent >= len(r.Declarations) || d.Parent == i {
			return Facts{}, fmt.Errorf("invalid parent %d for declaration %d", d.Parent, i)
		}
		f.Declarations = append(f.Declarations, Declaration{Kind: d.Kind, Parent: d.Parent, Callable: d.Callable})
	}
	// Capture analysis walks parent chains. Forward references are legal,
	// but every chain must terminate at a root.
	seen := make([]int, len(r.Declarations))
	for i := range r.Declarations {
		for j := i; j >= 0; j = r.Declarations[j].Parent {
			if seen[j] == i+1 {
				return Facts{}, fmt.Errorf("parent cycle at declaration %d", j)
			}
			if seen[j] != 0 {
				break
			}
			seen[j] = i + 1
		}
	}
	for _, c := range r.Calls {
		f.Calls = append(f.Calls, Call{Name: c.Name, Receiver: c.Receiver, Span: c.Span})
	}
	for _, ref := range r.References {
		f.References = append(f.References, Reference{Name: ref.Name, Receiver: ref.Receiver, Kind: ref.Kind, Span: ref.Span})
	}
	for _, h := range r.TypeRelations {
		f.TypeRelations = append(f.TypeRelations, TypeRelation{Name: h.Name, Module: h.Receiver, Kind: string(h.Kind), Span: h.Span})
	}
	return f, nil
}

// DecodeView rebuilds symbol lookup against the saved declaration ordinals.
// +spec=Never re-run analysis or reinsert edges: occurrence IDs refer to the original edge order.
// +link=component://docs/ir/README.md#跨进程复用
func DecodeView(ctx context.Context, dec *gob.Decoder) (View, error) {
	g, err := decodeGraph(ctx, dec)
	if err != nil {
		return View{}, err
	}
	return g.View(ctx)
}

func decodeGraph(ctx context.Context, dec *gob.Decoder) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var data graphRecord
	if err := dec.Decode(&data); err != nil {
		return nil, err
	}
	return data.restore(ctx)
}

func (d *graphRecord) restore(ctx context.Context) (*Result, error) {
	x := &Index{
		documentIndex: &documentIndex{Files: make(map[string]Facts, len(d.Files))}, Nodes: make(map[Ref]Node, len(d.Nodes)),
		Edges: d.Edges, Occurrences: make(map[string][]Occurrence),
	}
	g := Result{Index: x, Uses: make(map[string][]Use), recordedFindings: d.RecordedFindings, Bindings: d.Bindings}
	for i := range d.Files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := &d.Files[i]
		if _, exists := x.Files[r.Path]; exists || !fs.ValidPath(r.Path) {
			return nil, fmt.Errorf("invalid or duplicate document %q", r.Path)
		}
		f, err := r.facts()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.Path, err)
		}
		if err := x.declareSymbols(f); err != nil {
			return nil, err
		}
		x.Files[f.Path], g.Uses[f.Path] = f, r.Uses
		if len(r.Imports) > 0 {
			if x.imports == nil {
				x.imports = make(map[string][]ModuleResolution)
			}
			for ordinal, row := range r.Imports {
				if row.Status > ModuleMissing || !inSource(row.Span, f.Source) {
					return nil, fmt.Errorf("%s: invalid import %d", f.Path, ordinal)
				}
				for id, failure := range row.Failures {
					if id < 0 || failure.Reason == "" || !inSource(failure.Span, f.Source) {
						return nil, fmt.Errorf("%s: invalid binding %d of import %d", f.Path, id, ordinal)
					}
				}
			}
			x.imports[f.Path] = r.Imports
		}
		if len(r.Occurrences) != 0 {
			x.Occurrences[f.Path] = r.Occurrences
		}
	}
	for _, e := range d.Nodes {
		if e.Level != "" && e.Level.Validate() != nil {
			return nil, fmt.Errorf("invalid node level %q", e.Level)
		}
		if _, exists := x.Nodes[e.Ref]; exists {
			return nil, fmt.Errorf("duplicate entity %+v", e.Ref)
		}
		if b := e.Binding; b != nil && b.LocalState != NotApplicable {
			if e.NodeKind != pkg.Export || !b.IsLocalExport() || b.LocalState != Bound && b.LocalState != Candidates && b.LocalState != Unresolved {
				return nil, fmt.Errorf("invalid local export binding for %+v", e.Ref)
			}
		}
		if b := e.Binding; b != nil && b.Site.Import >= 0 {
			if e.Location == nil || b.Site.Import >= len(x.imports[e.Location.Path]) || e.Ref != b.Site.Ref(e.Location.Path) {
				return nil, fmt.Errorf("invalid import site for %+v", e.Ref)
			}
			b.module = x.ModuleResolution(e.Location.Path, b.Site.Import)
		}
		if a := e.Alias; a.direct() {
			if e.NodeKind != pkg.TypeAlias || a.Edge < 0 || a.Edge >= len(x.Edges) ||
				x.Edges[a.Edge].RelationKind != pkg.Aliases || x.Edges[a.Edge].Source != e.Ref {
				return nil, fmt.Errorf("invalid alias edge %d for %+v", a.Edge, e.Ref)
			}
		}
		x.Nodes[e.Ref] = e
	}
	if err := g.Verify(ctx); err != nil {
		return nil, err
	}
	if err := g.verifyArtifact(ctx); err != nil {
		return nil, err
	}
	return &g, nil
}
