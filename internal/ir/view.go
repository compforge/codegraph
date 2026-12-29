package ir

import (
	"context"
	"iter"
	"maps"
	"slices"
	"sort"

	"github.com/compforge/codegraph/pkg"
)

// View shares the completed index without exposing its mutable tables.
// +spec=After analysis, each backend may project the same facts repeatedly.
// Pointers and slices returned to callers are detached from the index.
// +link=component://docs/ir/README.md#共享索引
type View struct {
	PublicationView
	bindings []ReferenceBinding
	uses     map[string][]Use
	gaps     []Gap
}

// PublicationView borrows just the tables needed for selection and emission.
// +spec=Direct builds can drop semantic queries and working indexes after
// recording resolution counts and diagnostics, before allocating graph nodes.
// +link=component://docs/resource.md#关系存储
type PublicationView struct {
	index *Index
}

func (g *Result) PublicationView() PublicationView {
	x := g.Index
	return PublicationView{index: &Index{Files: x.Files, Entities: x.Entities, Edges: x.Edges, Occurrences: x.Occurrences}}
}

func (g *Result) View() View {
	v := g.PublicationView()
	v.index.groups = g.Index.groups
	return View{PublicationView: v, bindings: g.Bindings, uses: g.Uses, gaps: g.Gaps}
}

// Retain keeps a completed view beyond the lifetime of its compilation.
// +spec=Share immutable results, but never retain the working index or
// mutate a file that the builder may reuse for a later snapshot.
// +link=component://docs/ir/README.md#事实的生命周期
func (v View) Retain(ctx context.Context) (View, error) {
	x := v.index
	out := *x
	out.Files = make(map[string]Facts, len(x.Files))
	for path, f := range x.Files {
		if err := ctx.Err(); err != nil {
			return View{}, err
		}
		out.Files[path] = f.viewFacts()
	}
	if err := ctx.Err(); err != nil {
		return View{}, err
	}
	v.index = &out
	return v, nil
}

// Preserve the same syntax and original ordinals as fileRecord. Even a
// single slice into a full syntax table would keep its extensions alive.
func (f Facts) viewFacts() Facts {
	out := Facts{
		Path: f.Path, Language: f.Language, Gitlink: f.Gitlink, Symlink: f.Symlink,
		Source: f.Source, LineStarts: f.LineStarts, Manifest: f.Manifest,
		DeclarationGroups: f.DeclarationGroups, ResourceReferences: f.ResourceReferences,
		Declarations:  make([]Declaration, len(f.Declarations)),
		Calls:         make([]Call, len(f.Calls)),
		References:    make([]Reference, len(f.References)),
		TypeRelations: make([]TypeRelation, len(f.TypeRelations)),
	}
	for i, d := range f.Declarations {
		out.Declarations[i] = Declaration{Kind: d.Kind, Parent: d.Parent, Callable: d.Callable}
	}
	for i, c := range f.Calls {
		out.Calls[i] = Call{Name: c.Name, Receiver: c.Receiver, Span: c.Span}
	}
	for i, r := range f.References {
		out.References[i] = Reference{Name: r.Name, Receiver: r.Receiver, Kind: r.Kind, Span: r.Span}
	}
	for i, h := range f.TypeRelations {
		out.TypeRelations[i] = TypeRelation{Name: h.Name, Module: h.Module, Kind: h.Kind, Span: h.Span}
	}
	return out
}

func detached[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func (v View) Gaps() iter.Seq[Gap] { return slices.Values(v.gaps) }

func (u Use) detached() Use {
	u.Direct = detached(u.Direct)
	u.Bindings = slices.Clone(u.Bindings)
	for i, b := range u.Bindings {
		u.Bindings[i].Location = detached(b.Location)
	}
	return u
}

// Uses includes unresolved sites and roles omitted from navigation at O1.
func (v View) Uses(path string) iter.Seq[Use] {
	return func(yield func(Use) bool) {
		for _, u := range v.uses[path] {
			if !yield(u.detached()) {
				return
			}
		}
	}
}

// UseSpans yields document-local IDs in analysis order without copying bindings.
func (v View) UseSpans(path string) iter.Seq2[int, Span] {
	return func(yield func(int, Span) bool) {
		for id, u := range v.uses[path] {
			_, _, span := v.Syntax(path, u.UseSite)
			if !yield(id, span) {
				return
			}
		}
	}
}

// Use returns a detached use and its optional diagnostic for an ID from UseSpans.
func (v View) Use(path string, id int) (Use, *Gap) {
	u := v.uses[path][id]
	var gap *Gap
	if u.GapID != 0 {
		gap = detached(&v.gaps[u.GapID-1])
	}
	return u.detached(), gap
}

func (v View) Syntax(path string, site UseSite) (string, string, Span) {
	return site.Syntax(v.index.Files[path])
}

func (v View) Bindings() iter.Seq[ReferenceBinding] {
	return func(yield func(ReferenceBinding) bool) {
		for _, b := range v.bindings {
			b.Targets = slices.Clone(b.Targets)
			if !yield(b) {
				return
			}
		}
	}
}

func (v View) SymbolOf(ref Ref) Symbol {
	s := v.index.SymbolOf(ref)
	s.Declarations = slices.Clone(s.Declarations)
	return s
}

// EntityInfo covers selection and identity. Only materialized entities need
// detached comments, binding metadata and source locations.
type EntityInfo struct {
	Kind            pkg.NodeKind
	Local, Callable bool
	QualifiedName   string
	Start           int
}

func (e Entity) info() EntityInfo {
	info := EntityInfo{Kind: e.Kind, Local: e.Local, Callable: e.Callable, QualifiedName: e.QualifiedName}
	if e.Location != nil {
		info.Start = e.Location.Start
	}
	return info
}

func (v PublicationView) Info(ref Ref) EntityInfo { return v.index.Entities[ref].info() }

func (v PublicationView) Entities() iter.Seq2[Ref, EntityInfo] {
	return func(yield func(Ref, EntityInfo) bool) {
		for r, e := range v.index.Entities {
			if !yield(r, e.info()) {
				return
			}
		}
	}
}

func (v PublicationView) HasEntity(ref Ref) bool { _, ok := v.index.Entities[ref]; return ok }
func (v PublicationView) Entity(ref Ref) Entity {
	e := v.index.Entities[ref]
	e.Binding = detached(e.Binding)
	e.Location = detached(e.Location)
	e.SignatureLocation = detached(e.SignatureLocation)
	e.NameLocation = detached(e.NameLocation)
	e.Comments = slices.Clone(e.Comments)
	e.Documentation = slices.Clone(e.Documentation)
	return e
}

func (v PublicationView) InitializerOwner(ref Ref) (Ref, bool) { return v.index.InitializerOwner(ref) }

// EdgeView keeps proofs on the canonical edge, including when reached
// through a navigation occurrence. Selection never needs to copy proofs.
type EdgeView struct {
	Source, Target Ref
	Kind           pkg.RelationKind
	Confidence     Confidence
	Path           string
	Span           Span
	proofs         []Evidence
}

func (v PublicationView) Edge(id int) EdgeView {
	e := v.index.Edges[id]
	return EdgeView{Source: e.Source, Target: e.Target, Kind: e.Kind, Confidence: e.Confidence, Path: e.Path, Span: e.Span, proofs: e.Evidence}
}

func (v PublicationView) Edges() iter.Seq[EdgeView] {
	return func(yield func(EdgeView) bool) {
		for id := range v.index.Edges {
			if !yield(v.Edge(id)) {
				return
			}
		}
	}
}

func (e EdgeView) Evidence() iter.Seq[Evidence] {
	return func(yield func(Evidence) bool) {
		for _, p := range e.proofs {
			p.Location = detached(p.Location)
			if !yield(p) {
				return
			}
		}
	}
}

// Site is the source spelling of a recorded occurrence. A consumer has
// no need for the adapter's syntax tables or lexical scopes.
type Site struct {
	Occurrence
	Name, Receiver string
	Span
	Resource ResourceReference
}

func (v PublicationView) Occurrences(path string) iter.Seq[Site] {
	return func(yield func(Site) bool) {
		f := v.index.Files[path]
		for _, u := range v.index.Occurrences[path] {
			u.Direct = detached(u.Direct)
			u.Edges = slices.Clone(u.Edges)
			s := Site{Occurrence: u}
			s.Name, s.Receiver, s.Span = u.Syntax(f)
			if u.Kind == pkg.UsesResource {
				s.Resource = f.ResourceReferences[u.Ordinal]
			}
			if !yield(s) {
				return
			}
		}
	}
}

func (v PublicationView) Paths() iter.Seq[string]     { return maps.Keys(v.index.Files) }
func (v PublicationView) File(path string) SourceFile { return v.index.Files[path].SourceFile() }

// SourceFile offers source coordinates and text without lending out buffers.
type SourceFile struct {
	Path, Language, Gitlink, Symlink string
	source                           []byte
	lines                            []int
	manifest                         *Manifest
}

func (f Facts) SourceFile() SourceFile {
	return SourceFile{Path: f.Path, Language: f.Language, Gitlink: f.Gitlink, Symlink: f.Symlink, source: f.Source, lines: f.LineStarts, manifest: f.Manifest}
}
func (f SourceFile) Manifest() *Manifest   { return detached(f.manifest) }
func (f SourceFile) Text(span Span) string { return string(f.source[span.Start:span.End]) }
func (f SourceFile) Position(offset int) (line, column int) {
	line = max(1, sort.Search(len(f.lines), func(i int) bool { return f.lines[i] > offset }))
	return line, offset - f.lines[line-1] + 1
}
