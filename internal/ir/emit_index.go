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
// +spec=Share entity, edge, occurrence and finding tables. Copy syntax
// by ordinal so no slice retains frontend extensions or analysis inputs.
// +link=component://docs/resource.md#关系存储
type EmitIndex struct {
	imports          map[string][]ModuleResolution
	recordedFindings []Finding
	files            map[string]emitFile
	nodes            map[Ref]Node
	edges            []Edge
	occurrences      map[string][]Occurrence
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
	index := EmitIndex{
		files: make(map[string]emitFile, len(g.Files)), nodes: g.Nodes, edges: g.Edges,
		occurrences: g.Occurrences, imports: g.imports, recordedFindings: g.recordedFindings,
	}
	for path, f := range g.Files {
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

func (f emitFile) syntax(site SiteID) (string, string, Span) {
	var s syntaxRecord
	switch site.Kind {
	case SiteCall:
		s = f.calls[site.Ordinal]
	case SiteHeritage:
		s = f.typeRelations[site.Ordinal]
	case SiteResource:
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

// NodeInfo covers selection and identity. Only materialized entities need
// detached comments, binding metadata and source locations.
type NodeInfo struct {
	Kind            pkg.NodeKind
	Local, Callable bool
	QualifiedName   string
	Start           int
}

func (e Node) info() NodeInfo {
	info := NodeInfo{Kind: e.NodeKind, Local: e.Local, Callable: e.Callable, QualifiedName: e.QualifiedName}
	if e.Location != nil {
		info.Start = e.Location.Start
	}
	return info
}

var (
	_ graph.Graph[Ref, EdgeView] = EmitIndex{}
	_ graph.Endpoints[Ref]       = EdgeView{}
)

func (v EmitIndex) Nodes() iter.Seq[Ref] { return maps.Keys(v.nodes) }

// Directional queries include physical parents as well as source edges.
// Whole-graph consumers can read PhysicalParent while visiting each node.
func (v EmitIndex) Outgoing(ref Ref) iter.Seq[EdgeView] {
	return v.incident(ref, false)
}

func (v EmitIndex) Incoming(ref Ref) iter.Seq[EdgeView] {
	return v.incident(ref, true)
}

func (v EmitIndex) incident(ref Ref, incoming bool) iter.Seq[EdgeView] {
	return func(yield func(EdgeView) bool) {
		if !v.HasNode(ref) {
			return
		}
		if incoming && (ref.IsDirectory() || ref.IsDocument()) {
			for child, node := range v.nodes {
				if parent, ok := node.PhysicalParent(); ok && parent == ref && !yield(locationEdge(child, parent)) {
					return
				}
			}
		}
		if !incoming {
			if parent, ok := v.PhysicalParent(ref); ok && v.HasNode(parent) && !yield(locationEdge(ref, parent)) {
				return
			}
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

func (v EmitIndex) Info(ref Ref) NodeInfo { return v.nodes[ref].info() }

func (v EmitIndex) NodeInfos() iter.Seq2[Ref, NodeInfo] {
	return func(yield func(Ref, NodeInfo) bool) {
		for r, e := range v.nodes {
			if !yield(r, e.info()) {
				return
			}
		}
	}
}

func (v EmitIndex) PhysicalParent(ref Ref) (Ref, bool) {
	return v.nodes[ref].PhysicalParent()
}

func (v EmitIndex) HasNode(ref Ref) bool { _, ok := v.nodes[ref]; return ok }
func (v EmitIndex) Node(ref Ref) Node {
	e := v.nodes[ref]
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
	if !ref.IsDeclaration() || !x.nodes[ref].Local {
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
	graph.Edge[Ref]
	Kind       pkg.RelationKind
	Confidence Confidence
	Path       string
	Span       Span
	proofs     []Evidence
}

func locationEdge(child, parent Ref) EdgeView {
	basis := "document_path"
	if parent.IsDocument() {
		basis = "declaration_location"
	}
	return EdgeView{Edge: child.To(parent), Kind: pkg.LocatedIn, Confidence: Exact, proofs: []Evidence{{Basis: basis, Confidence: Exact}}}
}

// Only source edges have ordinals used by occurrences and checkpoints.
func (v EmitIndex) EdgeCount() int { return len(v.edges) }

func (v EmitIndex) Edge(id int) EdgeView {
	e := v.edges[id]
	return EdgeView{Edge: e.Edge, Kind: e.RelationKind, Confidence: e.Confidence, Path: e.Path, Span: e.Span, proofs: e.Evidence}
}

func (v EmitIndex) SourceEdges() iter.Seq[EdgeView] {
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
			s.Name, s.Receiver, s.Span = f.syntax(u.ID(path))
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
func (v EmitIndex) Findings() iter.Seq[Finding] { return findings(v.recordedFindings, v.imports) }
func (v EmitIndex) File(path string) SourceFile { return v.files[path].SourceFile }
