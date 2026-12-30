package ir

import (
	"context"
	"iter"
	"maps"
	"slices"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// EmitIndex is the read-only input to graph selection and emission.
// +spec=Share the completed entity, edge and occurrence tables. Copy syntax
// by ordinal so no slice retains frontend extensions or analysis inputs.
// +link=component://docs/resource.md#关系存储
type EmitIndex struct {
	files       map[string]emitFile
	entities    map[Ref]Entity
	edges       []Edge
	occurrences map[string][]Occurrence
}

type emitFile struct {
	SourceFile
	declarations                     []declarationRecord
	calls, references, typeRelations []syntaxRecord
	resources                        []ResourceReference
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

func (g *Result) EmitIndex(ctx context.Context) (EmitIndex, error) {
	x := g.Index
	index := EmitIndex{files: make(map[string]emitFile, len(x.Files)), entities: x.Entities, edges: x.Edges, occurrences: x.Occurrences}
	for path, f := range x.Files {
		if err := ctx.Err(); err != nil {
			return EmitIndex{}, err
		}
		index.files[path] = f.emitFile()
	}
	if err := ctx.Err(); err != nil {
		return EmitIndex{}, err
	}
	return index, nil
}

func (f Facts) emitFile() emitFile {
	out := emitFile{
		SourceFile: f.SourceFile(), resources: f.ResourceReferences,
		declarations:  make([]declarationRecord, len(f.Declarations)),
		calls:         make([]syntaxRecord, len(f.Calls)),
		references:    make([]syntaxRecord, len(f.References)),
		typeRelations: make([]syntaxRecord, len(f.TypeRelations)),
	}
	for i, d := range f.Declarations {
		out.declarations[i] = declarationRecord{d.Kind, d.Parent, d.Callable}
	}
	for i, c := range f.Calls {
		out.calls[i] = syntaxRecord{Name: c.Name, Receiver: c.Receiver, Span: c.Span}
	}
	for i, r := range f.References {
		out.references[i] = syntaxRecord{r.Name, r.Receiver, r.Kind, r.Span}
	}
	for i, h := range f.TypeRelations {
		out.typeRelations[i] = syntaxRecord{h.Name, h.Module, pkg.RelationKind(h.Kind), h.Span}
	}
	return out
}

func (f emitFile) syntax(site UseSite) (string, string, Span) {
	var s syntaxRecord
	switch site.Form {
	case pkg.Calls:
		s = f.calls[site.Ordinal]
	case pkg.Extends, pkg.Implements:
		s = f.typeRelations[site.Ordinal]
	case pkg.UsesResource:
		r := f.resources[site.Ordinal]
		return r.Name, r.Receiver, r.Span
	default:
		s = f.references[site.Ordinal]
	}
	return s.Name, s.Receiver, s.Span
}

func (d declarationRecord) isCallable() bool {
	return Declaration{Kind: d.Kind, Callable: d.Callable}.IsCallable()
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

var (
	_ graph.Graph[Ref, EdgeView] = EmitIndex{}
	_ graph.Node[Ref]            = Entity{}
	_ graph.Edge[Ref]            = EdgeView{}
)

func (v EmitIndex) Nodes() iter.Seq[Ref] { return maps.Keys(v.entities) }

// Directional queries scan the canonical edge table without retaining a
// per-entity index. Whole-graph consumers should range over Edges once.
func (v EmitIndex) Outgoing(ref Ref) iter.Seq[EdgeView] {
	return v.incident(ref, false)
}

func (v EmitIndex) Incoming(ref Ref) iter.Seq[EdgeView] {
	return v.incident(ref, true)
}

func (v EmitIndex) incident(ref Ref, incoming bool) iter.Seq[EdgeView] {
	return func(yield func(EdgeView) bool) {
		if !v.HasEntity(ref) {
			return
		}
		for i := range v.edges {
			endpoint := v.edges[i].Source
			if incoming {
				endpoint = v.edges[i].Target
			}
			if endpoint == ref && !yield(v.Edge(i)) {
				return
			}
		}
	}
}

func (v EmitIndex) Info(ref Ref) EntityInfo { return v.entities[ref].info() }

func (v EmitIndex) Entities() iter.Seq2[Ref, EntityInfo] {
	return func(yield func(Ref, EntityInfo) bool) {
		for r, e := range v.entities {
			if !yield(r, e.info()) {
				return
			}
		}
	}
}

func (v EmitIndex) HasEntity(ref Ref) bool { _, ok := v.entities[ref]; return ok }
func (v EmitIndex) Entity(ref Ref) Entity {
	e := v.entities[ref]
	e.Binding = detached(e.Binding)
	e.Location = detached(e.Location)
	e.SignatureLocation = detached(e.SignatureLocation)
	e.NameLocation = detached(e.NameLocation)
	e.Comments = slices.Clone(e.Comments)
	e.Documentation = slices.Clone(e.Documentation)
	return e
}

// InitializerOwner identifies only an immediate enclosing callable.
// Selection determines whether a dependency uses this owner.
// +link=component://docs/admission.md#局部绑定与依赖归属
func (x EmitIndex) InitializerOwner(ref Ref) (Ref, bool) {
	if !ref.IsDeclaration() || !x.entities[ref].Local {
		return Ref{}, false
	}
	decls := x.files[ref.Path].declarations
	parent := decls[ref.Declaration].Parent
	if parent < 0 || parent >= len(decls) || !decls[parent].isCallable() {
		return Ref{}, false
	}
	return DeclarationRef(ref.Path, parent), true
}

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

func (e EdgeView) SourceKey() Ref { return e.Source }
func (e EdgeView) TargetKey() Ref { return e.Target }

func (v EmitIndex) EdgeCount() int { return len(v.edges) }

func (v EmitIndex) Edge(id int) EdgeView {
	e := v.edges[id]
	return EdgeView{Source: e.Source, Target: e.Target, Kind: e.Kind, Confidence: e.Confidence, Path: e.Path, Span: e.Span, proofs: e.Evidence}
}

func (v EmitIndex) Edges() iter.Seq[EdgeView] {
	return func(yield func(EdgeView) bool) {
		for id := range v.edges {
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

func (v EmitIndex) Occurrences(path string) iter.Seq[Site] {
	return func(yield func(Site) bool) {
		f := v.files[path]
		for _, u := range v.occurrences[path] {
			u.Direct = detached(u.Direct)
			u.Edges = slices.Clone(u.Edges)
			s := Site{Occurrence: u}
			s.Name, s.Receiver, s.Span = f.syntax(u.UseSite)
			if u.Kind == pkg.UsesResource {
				s.Resource = f.resources[u.Ordinal]
			}
			if !yield(s) {
				return
			}
		}
	}
}

func (v EmitIndex) Paths() iter.Seq[string]     { return maps.Keys(v.files) }
func (v EmitIndex) File(path string) SourceFile { return v.files[path].SourceFile }
