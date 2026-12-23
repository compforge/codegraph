package ir

import (
	"context"
	"fmt"
	"path"
	"sort"

	"github.com/compforge/codegraph/pkg"
)

// Entity describes one graph endpoint. Identity provenance is independent of
// its concrete kind and of its role as a symbol or namespace.
type Entity struct {
	Entrypoint                    bool
	Binding                       *ModuleBinding
	Ref                           Ref
	Kind                          pkg.NodeKind
	Name, QualifiedName, Language string
	Location                      *SourceLocation
	NameLocation                  *SourceLocation
	SignatureLocation             *SourceLocation
	Comments                      []Comment
	Documentation                 []Documentation
}
type SourceLocation struct {
	Path string
	Span
}

// Organization supplies entities, document-level semantic owners, and evidence.
// Roots may refer to either source declarations or synthetic entities.
type Organization struct {
	Entities []Entity
	Roots    map[string]Ref
	Edges    []Edge
}
type BuildScope struct {
	DocumentTags map[string][]pkg.Tag
	Resolution   ResolutionContext
	Files        map[string]Facts
	Names        []string
	Module       string
}

func NewBuildScope(files map[string]Facts, module string) BuildScope {
	names := make([]string, 0, len(files))
	for p := range files {
		names = append(names, p)
	}
	sort.Strings(names)
	return BuildScope{Files: files, Names: names, Module: module}
}

// Index owns all entities and relation evidence for one build. Namespace views
// and source contributions are projections of these same relations.
type Index struct {
	groups        map[Ref]*Symbol
	limits        Limits
	err           error
	Resolution    ResolutionContext
	Reaching      map[string]ReachingDefinitions
	ModuleItems   map[string][]ModuleItem
	DirectImports map[SourceLocation]Ref // compiler-resolved import uses, including implicit namespace names
	Modules       map[ImportKey]ModuleMatch
	Exports       map[ExportKey]ExportBinding
	BoundImports  map[Ref]BoundImport
	Files         map[string]Facts
	Entities      map[Ref]Entity
	Roots         map[string]Ref
	Gitlinks      map[string]Ref
	Edges         []Edge
	edgeIDs       map[edgeKey]int
	EvidenceCount int

	members       map[Ref]map[string][]Ref
	contributions map[Ref][]int
	imports       map[Ref][]Ref
	Occurrences   map[string][]Occurrence

	// Built on demand once namespace membership is available.
	memberDocuments MemberDocuments
}

func NewIndex(files map[string]Facts) *Index {
	return &Index{Occurrences: make(map[string][]Occurrence), ModuleItems: map[string][]ModuleItem{}, edgeIDs: map[edgeKey]int{}, Files: files, Entities: map[Ref]Entity{}, Roots: map[string]Ref{}, Gitlinks: map[string]Ref{}, members: map[Ref]map[string][]Ref{}, contributions: map[Ref][]int{}}
}

// RegisterEntities records organization endpoints and roots. The compiler adds
// edges after every language has registered, so forward membership targets exist.
func (x *Index) RegisterEntities(o Organization) {
	for _, e := range o.Entities {
		x.registerEntity(e)
	}
	for p, root := range o.Roots {
		x.Roots[p] = root
	}
}
func (x *Index) Add(e Edge) {
	if x.err != nil {
		return
	}
	if !x.registerEdge(e) {
		return
	}
	e = x.Edges[len(x.Edges)-1]
	switch e.Kind {
	case "imports":
		if x.imports == nil {
			x.imports = make(map[Ref][]Ref)
		}
		x.imports[e.Source] = append(x.imports[e.Source], e.Target)
	case "declares":
		x.contributions[e.Target] = append(x.contributions[e.Target], len(x.Edges)-1)
	case "contains":
		name := x.Entities[e.Target].Name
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
	}
}

// ImportTargets returns the resolved endpoints of one source item or document.
func (x *Index) ImportTargets(source Ref) []Ref { return x.imports[source] }

// AddSources registers source entities before any organization or membership.
func (x *Index) AddSources(ctx context.Context, names []string) error {
	for _, p := range names {
		if err := x.Err(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		f := x.Files[p]
		x.declareSymbols(f)
		x.addModuleItems(f)
		ref := DocumentRef(p)
		if f.Gitlink != "" {
			x.Gitlinks[p] = ref
		}
		x.registerEntity(Entity{Ref: ref, Kind: "Document", Name: path.Base(p), Language: f.Language, Location: &SourceLocation{Path: p, Span: Span{End: len(f.Source)}}})
		for i, d := range f.Declarations {
			kind := ConcreteKind(d.Kind)
			if kind == "" {
				return fmt.Errorf("%s: unsupported declaration kind %q", p, d.Kind)
			}
			ref := DeclarationRef(p, i)
			e := Entity{Ref: ref, Kind: kind, Entrypoint: d.Entrypoint, Name: d.Name, QualifiedName: d.QualifiedName, Language: f.Language, Location: &SourceLocation{Path: p, Span: d.Span}, Comments: d.Comments, Documentation: d.Documentation}
			if d.NameSpan.End > d.NameSpan.Start {
				e.NameLocation = &SourceLocation{Path: p, Span: d.NameSpan}
			}
			if d.SignatureSpan.End > d.SignatureSpan.Start {
				e.SignatureLocation = &SourceLocation{Path: p, Span: d.SignatureSpan}
			}
			x.registerEntity(e)
			x.Add(Edge{Source: DocumentRef(p), Target: ref, Kind: "declares", Confidence: "exact", Basis: "source_declaration", Path: p, Span: d.Span})
		}
	}
	return nil
}

// PropertySite separates the declaration range from the navigation token.
type PropertySite struct {
	SourceLocation
	Key Span
}

// LiteralProperty interns a selected source key without introducing a lexical
// binding or adding a member to the surrounding function or module.
// +link=component://docs/analysis.md#对象字面量
func (x *Index) LiteralProperty(at PropertySite, name string) Ref {
	ref := Ref{Path: at.Path, Declaration: -1, kind: syntheticEntity, key: fmt.Sprintf("literal-property:%q:%d", at.Path, at.Key.Start)}
	if _, ok := x.Entities[ref]; ok {
		return ref
	}
	f := x.Files[at.Path]
	parent := SourceRef(at.Path, EnclosingDeclaration(f, at.Span))
	x.registerEntity(Entity{Ref: ref, Kind: pkg.Property, Name: name, QualifiedName: name, Language: f.Language, Location: &at.SourceLocation, NameLocation: &SourceLocation{Path: at.Path, Span: at.Key}})
	x.Add(Edge{Source: DocumentRef(at.Path), Target: ref, Kind: "declares", Confidence: Exact, Basis: "source_declaration", Path: at.Path, Span: at.Span})
	x.Add(Edge{Source: parent, Target: ref, Kind: "encloses", Confidence: Exact, Basis: "lexical_nesting", Path: at.Path, Span: at.Span})
	return ref
}

// AttachDeclarations records lexical nesting independently of semantic ownership.
// +spec=Every retained declaration has one encloses parent in its own document; binding never reparents that lexical edge.
// +why=`Source provenance cannot substitute for an absent semantic owner`
func (x *Index) AttachDeclarations(ctx context.Context, names []string) error {
	for _, p := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		x.attachExports(x.Files[p])
		decls := x.Files[p].Declarations
		for i, d := range decls {
			if d.Parent < -1 || d.Parent >= len(decls) {
				return fmt.Errorf("%s: invalid lexical parent for %s", p, d.Name)
			}
			if d.Parent >= 0 {
				parent := decls[d.Parent]
				if parent.Start > d.Start || parent.End < d.End || parent.End-parent.Start <= d.End-d.Start {
					return fmt.Errorf("%s: lexical parent must strictly enclose %s", p, d.Name)
				}
			}
			lexical := DocumentRef(p)
			if d.Parent >= 0 {
				lexical = DeclarationRef(p, d.Parent)
			}
			x.Add(Edge{Source: lexical, Target: DeclarationRef(p, i), Kind: "encloses", Confidence: "exact", Basis: "lexical_nesting", Path: p, Span: d.Span})
			owner, ok := x.Roots[p]
			basis := "namespace_member"
			if d.Parent >= 0 {
				owner, ok = DeclarationRef(p, d.Parent), true
				basis = "declaration"
			} else if d.Receiver != "" {
				continue
			}
			target := DeclarationRef(p, i)
			if ok && owner != target {
				x.Add(Edge{Source: owner, Target: target, Kind: "contains", Confidence: "exact", Basis: basis, Path: p, Span: d.Span})
			}
		}
	}
	return nil
}

func (e Entity) IsType() bool {
	switch e.Kind {
	case pkg.Struct, pkg.Interface, pkg.Class, pkg.Type, pkg.TypeAlias, pkg.Enum, pkg.Record, pkg.Trait, pkg.Union:
		return true
	}
	return false
}
