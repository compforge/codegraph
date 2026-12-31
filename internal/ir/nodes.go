package ir

import (
	"context"
	"fmt"
	"iter"
	"maps"
	"path"
	"sort"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// Node describes one graph endpoint. Identity provenance is independent of
// its concrete kind and of its role as a symbol or namespace.
type Node struct {
	graph.Node[Ref]
	pkg.NodeKind
	Entrypoint bool
	Callable   bool
	// Local marks a non-callable variable or constant outside module and namespace scope.
	Local                         bool
	Binding                       *ModuleBinding
	Alias                         *AliasBinding
	signature                     *Signature       // Preparation only. Structural types can carry frontend data.
	Summary                       *FunctionSummary // Only through call resolution.
	Name, QualifiedName, Language string
	Location                      *SourceLocation
	NameLocation                  *SourceLocation
	SignatureLocation             *SourceLocation
	Comments                      []Comment
	Documentation                 []Documentation
}

func (r Ref) Node() graph.Node[Ref] { return graph.Node[Ref]{Ref: r} }

type SourceLocation struct {
	Path string
	Span
}

type AnalysisScope struct {
	documentsByDir map[string][]string
	DocumentTags   map[string][]pkg.Tag
	Resolution     ResolutionContext
	Files          map[string]Facts
	Names          []string
}

func NewAnalysisScope(files map[string]Facts) AnalysisScope {
	names := make([]string, 0, len(files))
	for p := range files {
		names = append(names, p)
	}
	sort.Strings(names)
	return AnalysisScope{Files: files, Names: names}
}

// Index owns all entities and relation evidence for one build. Namespace views
// and source contributions are projections of these same relations.
type Index struct {
	*documentIndex
	source              *Index // retained only until the declaration pass
	pendingDeclarations []string

	groups        map[Ref]*Symbol
	limits        Limits
	err           error
	Resolution    ResolutionContext
	imports       map[string][]moduleResolution
	ModuleItems   map[string][]ModuleItem
	DirectImports map[SourceLocation]Ref // compiler-resolved import uses, including implicit namespace names
	Modules       map[ImportKey]ModuleMatch
	Exports       ExportTable
	BoundImports  map[Ref]BoundImport
	Nodes         map[Ref]Node
	Roots         map[string]Ref
	Gitlinks      map[string]Ref
	Edges         []Edge
	edgeIDs       map[uint64]int
	EvidenceCount int

	members      map[Ref]map[string][]Ref
	constructors map[Ref][]Ref
	// Occurrences stays nil until dependency finalization succeeds.
	Occurrences map[string][]Occurrence

	// Built on demand once namespace membership is available.
	memberDocuments MemberDocuments
}

// documentIndex shares the current document tables with call resolution.
// Only the compilation's private copy can release per-document flow inputs.
type documentIndex struct {
	Files    map[string]Facts
	Reaching map[string]ReachingDefinitions
}

func (x *documentIndex) Paths() iter.Seq[string]     { return maps.Keys(x.Files) }
func (x *documentIndex) File(path string) SourceFile { return x.Files[path].SourceFile() }

func NewIndex(files map[string]Facts) *Index {
	return &Index{ModuleItems: map[string][]ModuleItem{}, edgeIDs: map[uint64]int{}, documentIndex: &documentIndex{Files: files}, Nodes: map[Ref]Node{}, Roots: map[string]Ref{}, Gitlinks: map[string]Ref{}, members: map[Ref]map[string][]Ref{}}
}

func (x *Index) Add(e Edge) {
	if x.err != nil {
		return
	}
	if !x.registerEdge(e) {
		return
	}
	id := len(x.Edges) - 1
	switch e.RelationKind {
	case pkg.Aliases:
		x.indexTypeAlias(id)
	case pkg.Contains:
		x.indexMembership(&x.Edges[id])
	}
}

// Restore derived lookups from the canonical edges without charging them again.
func (x *Index) indexMembership(e *Edge) {
	member := x.Nodes[e.Target]
	name := member.Name
	if x.members[e.Source] == nil {
		x.members[e.Source] = map[string][]Ref{}
	}
	for _, ref := range x.members[e.Source][name] {
		if ref == e.Target {
			return
		}
	}
	x.members[e.Source][name] = append(x.members[e.Source][name], e.Target)
	x.memberDocuments = nil
	// +spec=Fresh and resumed call resolution derive constructor targets
	// from direct membership, independently of the constructor's spelling.
	// +link=component://docs/frontend/typescript.md#构造器
	if member.NodeKind == pkg.Constructor && e.Source.IsDeclaration() {
		if x.constructors == nil {
			x.constructors = make(map[Ref][]Ref)
		}
		x.constructors[e.Source] = append(x.constructors[e.Source], e.Target)
	}
}

// Constructors lists source implementations declared directly by the class.
func (x *Index) Constructors(class Ref) []Ref { return x.constructors[class] }

func (g *Graph) registerDocument(p string, f Facts) {
	x := g.Index
	ref := DocumentRef(p)
	if f.Namespace != nil || len(f.Declarations) != 0 || len(f.DeclarationGroups) != 0 || len(f.Imports) != 0 || len(f.ExportItems) != 0 {
		x.pendingDeclarations = append(x.pendingDeclarations, p)
	}
	g.Scope.Resolution.Providers.register(ref, f.ImportConfig)
	dir, _ := ref.ParentDirectory()
	g.Scope.documentsByDir[dir.Path] = append(g.Scope.documentsByDir[dir.Path], p)
	for parent := range Ancestors(p) {
		if _, exists := x.Nodes[parent]; exists {
			break
		}
		x.RegisterNode(Node{Node: parent.Node(), NodeKind: pkg.DirectoryNodeKind, Name: path.Base(parent.Path)})
	}
	if f.Gitlink != "" {
		x.Gitlinks[p] = ref
	}
	x.RegisterNode(Node{Node: ref.Node(), NodeKind: pkg.DocumentNodeKind, Name: path.Base(p), Language: f.Language, Location: &SourceLocation{Path: p, Span: Span{End: len(f.Source)}}})
}

// DeclareSources consumes just the documents registered since the last
// successful declaration pass. A failed solve can discard its private work.
func (x *Index) DeclareSources(ctx context.Context) error {
	if err := x.Err(); err != nil {
		return err
	}
	start := len(x.Edges)
	if err := x.declareDocuments(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if x.source != nil {
		x.source.retainDeclarations(x, start)
		x.source = nil
	}
	x.pendingDeclarations = nil
	return nil
}

// +spec=Each document contributes its declarations, namespace root and
// direct members together. Shared roots retain every document's evidence.
// +link=component://docs/ir/README.md#声明与符号身份
func (source *Index) retainDeclarations(work *Index, start int) {
	if source.groups == nil && work.groups != nil {
		source.groups = make(map[Ref]*Symbol)
	}
	for _, path := range work.pendingDeclarations {
		if items := work.ModuleItems[path]; len(items) > 0 {
			source.ModuleItems[path] = items
		}
	}
	for _, e := range work.Edges[start:] {
		switch e.RelationKind {
		case pkg.Declares:
			ref := e.Target
			source.Nodes[ref] = work.Nodes[ref]
			if group := work.groups[ref]; group != nil {
				source.groups[ref] = group
			}
		case pkg.OccursIn:
			source.Nodes[e.Source] = work.Nodes[e.Source]
		case pkg.InNamespace:
			source.Roots[e.Path] = e.Target
		case pkg.Contains:
			source.indexMembership(&e)
		}
		slot, _, _ := source.edgeSlot(e.Key())
		source.appendEdge(slot, e)
		source.EvidenceCount += len(e.Evidence)
	}
	source.pendingDeclarations = nil
}

func (x *Index) declareDocuments(ctx context.Context) error {
	for _, p := range x.pendingDeclarations {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := x.Files[p]
		if err := x.declareNamespace(p, f); err != nil {
			return err
		}
		if err := x.declareSymbols(f); err != nil {
			return err
		}
		scopes := declarationScopes(f)
		for i, d := range f.Declarations {
			if err := x.Err(); err != nil {
				return err
			}
			kind := ConcreteKind(d.Kind)
			if kind == "" {
				return fmt.Errorf("%s: unsupported declaration kind %q", p, d.Kind)
			}
			ref := DeclarationRef(p, i)
			e := Node{Node: ref.Node(), NodeKind: kind, Entrypoint: d.Entrypoint, Name: d.Name, QualifiedName: d.QualifiedName, Language: f.Language, Location: &SourceLocation{Path: p, Span: d.Span}, Comments: d.Comments, Documentation: d.Documentation}
			e.Callable = d.IsCallable()
			if !e.Callable && (kind == pkg.Variable || kind == pkg.Constant) {
				e.Local = localDeclaration(f, i, scopes)
			}
			if d.NameSpan.End > d.NameSpan.Start {
				e.NameLocation = &SourceLocation{Path: p, Span: d.NameSpan}
			}
			if d.SignatureSpan.End > d.SignatureSpan.Start {
				e.SignatureLocation = &SourceLocation{Path: p, Span: d.SignatureSpan}
			}
			x.RegisterNode(e)
			if err := x.declareStructure(ref, f.Declarations); err != nil {
				return err
			}
		}
		if err := x.declareModuleItems(ctx, f); err != nil {
			return err
		}
	}
	return x.Err()
}

// A declaration can contribute more than one binding. The first one
// determines its scope. Keep this lookup only while registering the file.
func declarationScopes(f Facts) []*Scope {
	if f.Lexical == nil || len(f.Lexical.Bindings) == 0 {
		return nil
	}
	scopes := make([]*Scope, len(f.Declarations))
	for _, b := range f.Lexical.Bindings {
		if b.Target >= 0 && b.Target < len(scopes) && scopes[b.Target] == nil && b.Scope >= 0 && b.Scope < len(f.Lexical.Scopes) {
			scopes[b.Target] = &f.Lexical.Scopes[b.Scope]
		}
	}
	return scopes
}

// +spec=Bindings include anonymous functions and blocks without a declaration
// parent. Only the block directly inside a namespace shares its global scope.
// +link=component://docs/admission.md#局部绑定与依赖归属
func localDeclaration(f Facts, i int, scopes []*Scope) bool {
	if scopes != nil && scopes[i] != nil {
		scope := scopes[i]
		switch scope.Kind {
		case "module", "namespace":
			return false
		case "block":
			return scope.Parent < 0 || f.Lexical.Scopes[scope.Parent].Kind != "namespace"
		}
		return true
	}
	// The lexical parent chain may still contain unvalidated forward references.
	parent := f.Declarations[i].Parent
	for remaining := len(f.Declarations); parent >= 0 && parent < len(f.Declarations) && remaining > 0; remaining-- {
		d := f.Declarations[parent]
		if d.Kind != "module" && d.Kind != "namespace" {
			return true
		}
		parent = d.Parent
	}
	return false
}

// PropertySite separates the declaration range from the navigation token.
type PropertySite struct {
	SourceLocation
	Key Span
}

// LiteralProperty interns a selected source key without introducing a lexical
// binding or adding a member to the surrounding function or module.
// +link=component://docs/compiler/analysis.md#对象字面量
func (x *Index) LiteralProperty(at PropertySite, name string) Ref {
	ref := at.Ref()
	if _, ok := x.Nodes[ref]; ok {
		return ref
	}
	f := x.Files[at.Path]
	parent := SourceRef(at.Path, EnclosingDeclaration(f, at.Span))
	x.RegisterNode(Node{Node: ref.Node(), NodeKind: pkg.Property, Name: name, QualifiedName: name, Language: f.Language, Location: &at.SourceLocation, NameLocation: &SourceLocation{Path: at.Path, Span: at.Key}})
	x.Add(Edge{Edge: DocumentRef(at.Path).To(ref), RelationKind: "declares", Confidence: Exact, Basis: "source_declaration", Path: at.Path, Span: at.Span})
	x.Add(Edge{Edge: parent.To(ref), RelationKind: "encloses", Confidence: Exact, Basis: "lexical_nesting", Path: at.Path, Span: at.Span})
	return ref
}

// +spec=Every retained declaration has one encloses parent in its own document.
// A receiver or namespace can change semantic ownership without reparenting it.
// +link=component://docs/ir/README.md#声明与符号身份
func (x *Index) declareStructure(ref Ref, decls []Declaration) error {
	d := decls[ref.Declaration]
	if d.Parent < -1 || d.Parent >= len(decls) {
		return fmt.Errorf("%s: invalid lexical parent for %s", ref.Path, d.Name)
	}
	if d.Parent >= 0 {
		parent := decls[d.Parent]
		if parent.Start > d.Start || parent.End < d.End || parent.End-parent.Start <= d.End-d.Start {
			return fmt.Errorf("%s: lexical parent must strictly enclose %s", ref.Path, d.Name)
		}
	}
	x.Add(Edge{Edge: DocumentRef(ref.Path).To(ref), RelationKind: pkg.Declares, Confidence: Exact, Basis: "source_declaration", Path: ref.Path, Span: d.Span})
	edge := SourceRef(ref.Path, d.Parent).To(ref)
	x.Add(Edge{Edge: edge, RelationKind: pkg.Encloses, Confidence: Exact, Basis: "lexical_nesting", Path: ref.Path, Span: d.Span})
	if d.Parent >= 0 {
		x.Add(Edge{Edge: edge, RelationKind: pkg.Contains, Confidence: Exact, Basis: "declaration", Path: ref.Path, Span: d.Span})
	} else if owner, ok := x.Roots[ref.Path]; ok && owner != ref && d.Receiver == "" {
		x.Add(Edge{Edge: owner.To(ref), RelationKind: pkg.Contains, Confidence: Exact, Basis: "namespace_member", Path: ref.Path, Span: d.Span})
	}
	return x.Err()
}

func (e Node) IsType() bool {
	switch e.NodeKind {
	case pkg.Struct, pkg.Interface, pkg.Class, pkg.Type, pkg.TypeAlias, pkg.Enum, pkg.Record, pkg.Trait, pkg.Union:
		return true
	}
	return false
}
