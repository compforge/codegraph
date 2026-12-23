package ir

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/compforge/codegraph/pkg"
)

// ModuleBinding contains source spelling only. BoundImport belongs to a single compilation.
type ModuleBinding struct {
	Specifier, ImportedName, LocalName, ExportedName, Form string
	TypeOnly                                               bool
}

type ExportItem struct {
	Name, Local    string
	Span, NameSpan Span
	TypeOnly       bool
}

type ModuleItem struct {
	Ref            Ref
	Kind           pkg.NodeKind
	Name           string
	Span, NameSpan Span
	Binding        ModuleBinding
	Owner          int
	// Local exports have no import site. A statement without a binding
	// has a valid import index and a negative binding index.
	Site ImportSite
}

func (site ImportSite) Ref(path string) Ref {
	return ImportItemRef(path, site.Import, site.Binding)
}

func ImportItemRef(path string, imp, binding int) Ref {
	return SyntheticRef(fmt.Sprintf("import-item:%q:%d:%d", path, imp, binding))
}
func ExportItemRef(path string, item int) Ref {
	return SyntheticRef(fmt.Sprintf("export-item:%q:%d", path, item))
}

// ModuleItems keeps each imported/exported source item even without an endpoint.
// Statement spans continue to serve lexical lookup; item spans serve navigation.
func ModuleItems(f Facts) []ModuleItem {
	var out []ModuleItem
	for i, imp := range f.Imports {
		specifier := imp.Path
		if imp.From != "" {
			specifier = imp.From
		}
		if imp.Relative > 0 && !strings.HasPrefix(specifier, ".") {
			specifier = strings.Repeat(".", imp.Relative) + specifier
		}
		if len(imp.Bindings) == 0 {
			form, local := "side_effect", imp.Alias
			if f.Language == "go" {
				form = "namespace"
				if local == "_" {
					form, local = "side_effect", ""
				}
				if local == "." {
					form, local = "wildcard", ""
				}
			} else if f.Language == "python" {
				form = "wildcard"
			}
			if imp.Dynamic {
				form = "dynamic"
			}
			site := ImportSite{Import: i, Binding: -1}
			out = append(out, ModuleItem{Ref: site.Ref(f.Path), Kind: "Import", Name: specifier, Span: imp.Span,
				Binding: ModuleBinding{Specifier: specifier, LocalName: local, Form: form}, Site: site, Owner: EnclosingDeclaration(f, imp.Span)})
		}
		for j, b := range imp.Bindings {
			span := b.ItemSpan
			if span.End <= span.Start {
				span = b.Span
			}
			form := "named"
			if b.Name == "default" {
				form = "default"
			}
			if b.Namespace {
				form = "namespace"
			} else if b.Name == "*" {
				form = "wildcard"
			}
			site := ImportSite{Import: i, Binding: j}
			item := ModuleItem{Ref: site.Ref(f.Path), Kind: "Import", Name: cmp.Or(b.Local, b.Name, specifier), Span: span, NameSpan: b.NameSpan,
				Binding: ModuleBinding{Specifier: specifier, ImportedName: b.Name, LocalName: b.Local, Form: form, TypeOnly: b.TypeOnly}, Site: site, Owner: EnclosingDeclaration(f, b.Span)}
			if b.ReExport {
				item.Kind = "Export"
				item.Binding.LocalName = ""
				item.Binding.ExportedName = b.Local
				if form == "wildcard" {
					item.Binding.ExportedName = ""
				}
			}
			out = append(out, item)
		}
	}
	for i, e := range f.ExportItems {
		form := "named"
		if e.Name == "default" {
			form = "default"
		}
		// An SDK declaration may include its own export modifiers. The
		// export belongs to the containing scope, just like the declaration.
		owner := EnclosingDeclaration(f, e.Span)
		if owner >= 0 && f.Declarations[owner].Span == e.Span {
			owner = f.Declarations[owner].Parent
		}
		out = append(out, ModuleItem{Ref: ExportItemRef(f.Path, i), Kind: "Export", Name: e.Name, Span: e.Span, NameSpan: e.NameSpan,
			Binding: ModuleBinding{LocalName: e.Local, ExportedName: e.Name, Form: form, TypeOnly: e.TypeOnly}, Site: ImportSite{Import: -1, Binding: -1}, Owner: owner})
	}
	return out
}

func (x *Index) addModuleItems(f Facts) {
	x.ModuleItems[f.Path] = ModuleItems(f)
	for _, item := range x.ModuleItems[f.Path] {
		binding := item.Binding
		e := Entity{Ref: item.Ref, Kind: item.Kind, Name: item.Name, Language: f.Language, Location: &SourceLocation{Path: f.Path, Span: item.Span}, Binding: &binding}
		if item.NameSpan.End > item.NameSpan.Start {
			e.NameLocation = &SourceLocation{Path: f.Path, Span: item.NameSpan}
		}
		x.registerEntity(e)
		x.Add(Edge{Source: item.Ref, Target: SourceRef(f.Path, item.Owner), Kind: "occurs_in", Confidence: Exact, Basis: "source_module_item", Path: f.Path, Span: item.Span})
	}
}
func (x *Index) attachExports(f Facts) {
	for _, item := range x.ModuleItems[f.Path] {
		if item.Kind != "Export" {
			continue
		}
		owner := x.Roots[f.Path]
		if item.Owner >= 0 {
			owner = DeclarationRef(f.Path, item.Owner)
		}
		if owner == (Ref{}) {
			owner = DocumentRef(f.Path)
		}
		x.Add(Edge{Source: owner, Target: item.Ref, Kind: "exports", Confidence: Exact, Basis: "source_export", Path: f.Path, Span: item.Span})
	}
}

// LocalImport identifies the source item for an inline import or a visible
// import binding. Selecting obj.member does not bind member to the obj import.
func (x *Index) LocalImport(f Facts, name string, span Span, space BindingSpace) (Ref, bool) {
	if item, ok := x.DirectImports[SourceLocation{Path: f.Path, Span: span}]; ok {
		return item, true
	}
	if item, ok := f.Lexical.InlineImport(span); ok {
		return item.Ref(f.Path), true
	}
	bs := x.VisibleBindings(f, name, span, space)
	if len(bs) == 1 && bs[0].Kind == "import" {
		return bs[0].Item.Ref(f.Path), true
	}
	return Ref{}, false
}

// BoundImport keeps the immediate navigation targets and the declarations
// reachable through one source item. Namespace members are queried on demand.
// +spec=Compilation never writes resolved endpoints back into cached file facts.
// +link=component://docs/compiler.md
type BoundImport struct {
	ExportBinding
	Failure       string // Failure of this named import, before looking up uses.
	Namespace     bool
	MemberModules []string
	Confidence    Confidence
	TypeOnly      bool
}
