package ir

import (
	"cmp"
	"context"
	"strings"

	"github.com/compforge/codegraph/pkg"
)

// +spec=The adapter records the syntax of each item. Quoted export names,
// including "*", "default" and "", do not select a different form.
// +link=component://docs/compiler/analysis.md#模块导出表
const (
	FormNamed      = "named"
	FormDefault    = "default"
	FormNamespace  = "namespace"
	FormWildcard   = "wildcard"
	FormSideEffect = "side_effect"
	FormDynamic    = "dynamic"
)

// ImportDemand selects original import ordinals for document discovery.
// A nil demand keeps all imports when proof is unavailable.
type ImportDemand []bool

func (d ImportDemand) Includes(ordinal int) bool { return d == nil || d[ordinal] }

// ModuleBinding links the source spelling to this graph's import statement.
type ModuleBinding struct {
	Site                                                   ImportSite
	module                                                 *moduleResolution
	Specifier, ImportedName, LocalName, ExportedName, Form string
	TypeOnly                                               bool
}

type ExportItem struct {
	Name, Local, Form string
	Span, NameSpan    Span
	TypeOnly          bool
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

// ModuleName identifies the source module separately from an imported member.
func (i Import) ModuleName() string {
	if i.From != "" {
		return i.From
	}
	return i.Path
}

// ModuleItems keeps each imported/exported source item even without an endpoint.
// Statement spans continue to serve lexical lookup; item spans serve navigation.
func ModuleItems(f Facts) []ModuleItem {
	var out []ModuleItem
	for i, imp := range f.Imports {
		specifier := imp.ModuleName()
		if imp.Relative > 0 && !strings.HasPrefix(specifier, ".") {
			specifier = strings.Repeat(".", imp.Relative) + specifier
		}
		if len(imp.Bindings) == 0 {
			local := ""
			if imp.Form == FormNamespace {
				local = imp.Alias
			}
			site := ImportSite{Import: i, Binding: -1}
			out = append(out, ModuleItem{Ref: site.Ref(f.Path), Kind: "Import", Name: specifier, Span: imp.Span,
				Binding: ModuleBinding{Specifier: specifier, LocalName: local, Form: imp.Form}, Site: site, Owner: EnclosingDeclaration(f, imp.Span)})
		}
		for j, b := range imp.Bindings {
			span := b.ItemSpan
			if span.End <= span.Start {
				span = b.Span
			}
			site := ImportSite{Import: i, Binding: j}
			item := ModuleItem{Ref: site.Ref(f.Path), Kind: "Import", Name: cmp.Or(b.Local, b.Name, specifier), Span: span, NameSpan: b.NameSpan,
				Binding: ModuleBinding{Specifier: specifier, ImportedName: b.Name, LocalName: b.Local, Form: b.Form, TypeOnly: b.TypeOnly}, Site: site, Owner: EnclosingDeclaration(f, b.Span)}
			if b.ReExport {
				item.Kind = "Export"
				item.Name = b.Local
				item.Binding.LocalName = ""
				if b.Form != FormWildcard {
					item.Binding.ExportedName = b.Local
				}
			}
			out = append(out, item)
		}
	}
	for i, e := range f.ExportItems {
		// An SDK declaration may include its own export modifiers. The
		// export belongs to the containing scope, just like the declaration.
		owner := EnclosingDeclaration(f, e.Span)
		if owner >= 0 && f.Declarations[owner].Span == e.Span {
			owner = f.Declarations[owner].Parent
		}
		out = append(out, ModuleItem{Ref: ExportItemRef(f.Path, i), Kind: "Export", Name: e.Name, Span: e.Span, NameSpan: e.NameSpan,
			Binding: ModuleBinding{LocalName: e.Local, ExportedName: e.Name, Form: e.Form, TypeOnly: e.TypeOnly}, Site: ImportSite{Import: -1, Binding: -1}, Owner: owner})
	}
	return out
}

// DeclareModuleItems gives each solve its own binding slots. A newly
// admitted provider can change an import in a previously declared file.
func (x *Index) DeclareModuleItems(ctx context.Context, names []string) error {
	for _, p := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		x.addModuleItems(x.Files[p])
		x.attachExports(x.Files[p])
		if err := x.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (x *Index) addModuleItems(f Facts) {
	x.ModuleItems[f.Path] = ModuleItems(f)
	if len(f.Imports) > 0 {
		if x.imports == nil {
			x.imports = make(map[string][]moduleResolution)
		}
		rows := make([]moduleResolution, len(f.Imports))
		for i, imp := range f.Imports {
			rows[i] = moduleResolution{Reference: imp.Path, Span: imp.Span}
		}
		x.imports[f.Path] = rows
	}
	for _, item := range x.ModuleItems[f.Path] {
		binding := item.Binding
		binding.Site = item.Site
		if item.Site.Import >= 0 {
			binding.module = &x.imports[f.Path][item.Site.Import]
		}
		e := Node{Node: item.Ref.Node(), NodeKind: item.Kind, Name: item.Name, Language: f.Language, Location: &SourceLocation{Path: f.Path, Span: item.Span}, Binding: &binding}
		if item.NameSpan.End > item.NameSpan.Start {
			e.NameLocation = &SourceLocation{Path: f.Path, Span: item.NameSpan}
		}
		x.RegisterNode(e)
		x.Add(Edge{Edge: item.Ref.To(SourceRef(f.Path, item.Owner)), RelationKind: "occurs_in", Confidence: Exact, Basis: "source_module_item", Path: f.Path, Span: item.Span})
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
		x.Add(Edge{Edge: owner.To(item.Ref), RelationKind: "exports", Confidence: Exact, Basis: "source_export", Path: f.Path, Span: item.Span})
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

// CallQualifier identifies the import at the receiver token of a module
// selector. A local object with the same name supplies no module evidence.
// +spec=Only a visible namespace binding qualifies a call. Do not promote
// methods of imported values or infer package ownership from spelling.
// +link=component://docs/ir/README.md#共享分析进展
func (x *Index) CallQualifier(f Facts, call Call) *Ref {
	if call.Receiver == "" || call.ComputedReceiver {
		return nil
	}
	receiver, ok := f.MemberReceivers[call.NameSpan]
	if !ok {
		return nil
	}
	ref, ok := x.LocalImport(f, call.Receiver, receiver, ValueSpace)
	if !ok || !x.namespaceImport(f.Path, ref) {
		return nil
	}
	return &ref
}

func (x *Index) namespaceImport(path string, ref Ref) bool {
	n := x.Nodes[ref]
	return n.NodeKind == pkg.Import && n.Location != nil && n.Location.Path == path &&
		n.Binding != nil && n.Binding.Form == FormNamespace && !n.Binding.TypeOnly
}

// BoundImport keeps the immediate navigation targets and the declarations
// reachable through one source item. Namespace members are queried on demand.
// +spec=Compilation never writes resolved endpoints back into cached file facts.
// +link=component://docs/compiler/README.md
type BoundImport struct {
	Targets   *BindingTargets
	Failure   string // Failure of this named import, before looking up uses.
	Namespace *NamespaceImport
	TypeOnly  bool
}

// NamespaceImport defers member lookup until a use supplies the name.
type NamespaceImport struct {
	Modules    []string
	Confidence Confidence
}
