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
// +link=component://docs/compiler/ir.md#跨进程复用
type fileRecord struct {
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

type declarationRecord struct {
	Kind     string
	Parent   int
	Callable bool
}

type syntaxRecord struct {
	Name, Receiver string
	Kind           pkg.RelationKind
	Span           Span
}

// graphRecord preserves semantic facts shared by checkpoints and completed
// artifacts. Only a completed graph contains navigation occurrences.
type graphRecord struct {
	Files    []fileRecord
	Entities []Entity
	Edges    []Edge
	Bindings []ReferenceBinding
	Gaps     []Gap
}

func (v View) fileRecord(path string) fileRecord {
	f := v.index.Files[path]
	out := fileRecord{
		Path: path, Language: f.Language, Gitlink: f.Gitlink, Symlink: f.Symlink, Source: f.Source, Manifest: f.Manifest,
		DeclarationGroups: f.DeclarationGroups, ResourceReferences: f.ResourceReferences, Uses: v.uses[path], Occurrences: v.index.Occurrences[path],
	}
	for _, d := range f.Declarations {
		out.Declarations = append(out.Declarations, declarationRecord{d.Kind, d.Parent, d.Callable})
	}
	for _, c := range f.Calls {
		out.Calls = append(out.Calls, syntaxRecord{Name: c.Name, Receiver: c.Receiver, Span: c.Span})
	}
	for _, r := range f.References {
		out.References = append(out.References, syntaxRecord{r.Name, r.Receiver, r.Kind, r.Span})
	}
	for _, h := range f.TypeRelations {
		out.TypeRelations = append(out.TypeRelations, syntaxRecord{h.Name, h.Module, pkg.RelationKind(h.Kind), h.Span})
	}
	return out
}

// Encode writes the completed semantic graph for the backend.
func (v View) Encode(ctx context.Context, enc *gob.Encoder) error {
	return encodeGraph(ctx, enc, v)
}

// Encode only durable facts. Adapters and runtime indexes stay in memory.
func encodeGraph(ctx context.Context, enc *gob.Encoder, v View) error {
	data := graphRecord{Edges: v.index.Edges, Bindings: v.bindings, Gaps: v.gaps}
	for path := range v.Paths() {
		if err := ctx.Err(); err != nil {
			return err
		}
		data.Files = append(data.Files, v.fileRecord(path))
	}
	data.Entities = slices.Collect(maps.Values(v.index.Entities))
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
// +link=component://docs/compiler/ir.md#跨进程复用
func DecodeView(ctx context.Context, dec *gob.Decoder) (View, error) {
	g, err := decodeGraph(ctx, dec)
	if err != nil {
		return View{}, err
	}
	return g.View(), nil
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
		Files: make(map[string]Facts, len(d.Files)), Entities: make(map[Ref]Entity, len(d.Entities)),
		Edges: d.Edges, Occurrences: make(map[string][]Occurrence),
	}
	g := Result{Index: x, Uses: make(map[string][]Use), Gaps: d.Gaps, Bindings: d.Bindings}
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
		if len(r.Occurrences) != 0 {
			x.Occurrences[f.Path] = r.Occurrences
		}
	}
	for _, e := range d.Entities {
		if _, exists := x.Entities[e.Ref]; exists {
			return nil, fmt.Errorf("duplicate entity %+v", e.Ref)
		}
		x.Entities[e.Ref] = e
	}
	if err := g.Verify(ctx); err != nil {
		return nil, err
	}
	if err := g.verifyArtifact(ctx); err != nil {
		return nil, err
	}
	return &g, nil
}
