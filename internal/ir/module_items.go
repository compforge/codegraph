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

// ImportID identifies a module lookup in one snapshot. Ordinal indexes the
// original Facts.Imports, before demand filtering. A statement can contain
// several imports and an import can introduce several bindings.
// +link=component://docs/ir/README.md#导入完整性
type ImportID struct {
	Path    string
	Ordinal int
}

// ImportDemand selects original import ordinals for document discovery.
// A nil demand keeps all imports when proof is unavailable.
type ImportDemand []struct {
	Required bool
	// Names are public names in the target module, before local aliases.
	// A required import with no names needs the whole module.
	Names []string
}

func (d ImportDemand) Includes(ordinal int) bool { return d == nil || d[ordinal].Required }

// ModuleBinding records the source spelling. Each solve attaches the shared
// statement decision and per-name targets to a private copy of the binding.
// Local exports have no import site. Imports without a named binding
// have a negative binding ordinal.
type ModuleBinding struct {
	Site                                                   ImportSite
	Specifier, ImportedName, LocalName, ExportedName, Form string
	TypeOnly                                               bool

	module *ModuleResolution
	bound  *BoundImport

	// Only local exports have a direct lookup in the defining scope.
	LocalState   MatchState
	localTargets []BindingTarget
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
	Owner          int
	// The immutable source binding is shared with the retained node.
	*ModuleBinding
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
			out = append(out, ModuleItem{Ref: site.Ref(f.Path), Kind: pkg.Import, Name: specifier, Span: imp.Span,
				ModuleBinding: &ModuleBinding{Site: site, Specifier: specifier, LocalName: local, Form: imp.Form}, Owner: EnclosingDeclaration(f, imp.Span)})
		}
		for j, b := range imp.Bindings {
			span := b.ItemSpan
			if span.End <= span.Start {
				span = b.Span
			}
			site := ImportSite{Import: i, Binding: j}
			item := ModuleItem{Ref: site.Ref(f.Path), Kind: pkg.Import, Name: cmp.Or(b.Local, b.Name, specifier), Span: span, NameSpan: b.NameSpan,
				ModuleBinding: &ModuleBinding{Site: site, Specifier: specifier, ImportedName: b.Name, LocalName: b.Local, Form: b.Form, TypeOnly: b.TypeOnly}, Owner: EnclosingDeclaration(f, b.Span)}
			if b.ReExport {
				item.Kind = pkg.Export
				item.Name = b.Local
				item.LocalName = ""
				if b.Form != FormWildcard {
					item.ExportedName = b.Local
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
		out = append(out, ModuleItem{Ref: ExportItemRef(f.Path, i), Kind: pkg.Export, Name: e.Name, Span: e.Span, NameSpan: e.NameSpan,
			ModuleBinding: &ModuleBinding{Site: ImportSite{Import: -1, Binding: -1}, LocalName: e.Local, ExportedName: e.Name, Form: e.Form, TypeOnly: e.TypeOnly}, Owner: owner})
	}
	return out
}

// +spec=Each source item has a fixed occurrence and each export has an
// owner even when its module or local target has not been resolved.
// +link=component://docs/ir/README.md#导入完整性
func (x *Graph) declareModuleItems(ctx context.Context, f Facts) error {
	items := ModuleItems(f)
	if len(items) == 0 {
		return nil
	}
	x.ModuleItems[f.Path] = items
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := Node{Node: item.Ref.Node(), NodeKind: item.Kind, Name: item.Name, Language: f.Language, Location: &SourceLocation{Path: f.Path, Span: item.Span}, Binding: item.ModuleBinding}
		if item.NameSpan.End > item.NameSpan.Start {
			e.NameLocation = &SourceLocation{Path: f.Path, Span: item.NameSpan}
		}
		x.RegisterNode(e)
		owner := SourceRef(f.Path, item.Owner)
		x.AddEvidence(
			EdgeKey{Source: item.Ref, Target: owner, Kind: pkg.OccursIn, Path: f.Path, Span: item.Span},
			Evidence{Confidence: Exact, Basis: "source_module_item"},
		)
		if item.Kind == pkg.Export {
			if root, ok := x.Roots[f.Path]; ok && item.Owner < 0 {
				owner = root
			}
			x.AddEvidence(
				EdgeKey{Source: owner, Target: item.Ref, Kind: pkg.Exports, Path: f.Path, Span: item.Span},
				Evidence{Confidence: Exact, Basis: "source_export"},
			)
		}
		if err := x.Err(); err != nil {
			return err
		}
	}
	return nil
}

// Local exports bind to a declaration or import in this scope. Re-exports
// have an import site, including named, namespace and wildcard forms.
func (b *ModuleBinding) IsLocalExport() bool { return b.Site.Import < 0 }

// +spec=Both export linking and alias emission use the same immediate targets.
// Keep the source binding immutable across solves, including failed ones.
// +link=component://docs/ir/README.md#导出完整性
func (x *Graph) RecordLocalExport(ref Ref, targets []BindingTarget) {
	n := x.Nodes[ref]
	b := *n.Binding
	b.localTargets = x.UniqueBindingTargets(targets)
	b.LocalState = x.TargetState(b.localTargets)
	n.Binding = &b
	x.Nodes[ref] = n
}

// LocalExportTargets borrows the first hop until FinishPreparation.
// The aliases edges retain the targets after linking.
func (n Node) LocalExportTargets() []BindingTarget {
	if n.Binding == nil {
		return nil
	}
	return n.Binding.localTargets
}

// PrepareImports gives each solve a fresh decision per import statement.
// Only imports and re-exports borrow a decision. Local exports bind in the export pass.
// +link=component://docs/ir/README.md#导入完整性
func (x *Graph) PrepareImports(ctx context.Context) error {
	for path, items := range x.ModuleItems {
		if err := ctx.Err(); err != nil {
			return err
		}
		imports := x.Files[path].Imports
		if len(imports) == 0 {
			continue
		}
		if x.imports == nil {
			x.imports = make(map[string][]ModuleResolution)
		}
		rows := make([]ModuleResolution, len(imports))
		for i, imp := range imports {
			rows[i] = ModuleResolution{Reference: imp.Path, Span: imp.Span}
		}
		x.imports[path] = rows
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			if item.Site.Import < 0 {
				continue
			}
			binding := *item.ModuleBinding
			binding.module = &rows[item.Site.Import]
			n := x.Nodes[item.Ref]
			n.Binding = &binding
			x.Nodes[item.Ref] = n
		}
	}
	return nil
}

// LocalImport identifies the source item for an inline import or a visible
// import binding. Selecting obj.member does not bind member to the obj import.
func (x *Graph) LocalImport(f Facts, name string, span Span, space BindingSpace) (Ref, bool) {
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

// CallQualifier looks up the receiver token when no reference participated.
// +spec=Only a visible namespace binding qualifies a call. Do not promote
// methods of imported values or infer package ownership from spelling.
// +link=component://docs/ir/README.md#共享分析进展
func (x *Graph) CallQualifier(f Facts, call Call) *Ref {
	receiver, ok := f.ReceiverSpan(call)
	if !ok {
		return nil
	}
	return x.namespaceQualifier(f, call.Receiver, receiver)
}

func (x *Graph) namespaceQualifier(f Facts, name string, receiver Span) *Ref {
	ref, ok := x.LocalImport(f, name, receiver, ValueSpace)
	if !ok || !x.namespaceImport(f.Path, ref) {
		return nil
	}
	return &ref
}

func (x *Result) namespaceImport(path string, ref Ref) bool {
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
	Namespace *NamespaceImport
}

// BoundImport borrows this item's lookup targets until FinishPreparation.
// A local export or a binding that has not been analyzed has no such result.
func (n Node) BoundImport() *BoundImport {
	if n.Binding == nil {
		return nil
	}
	return n.Binding.bound
}

// +spec=Only the solve-local copy of the source item may hold targets.
// The statement retains the name failure after preparation and across checkpoints.
// +link=component://docs/ir/README.md#导入完整性
func (x *Graph) RecordImportBinding(ref Ref, bound BoundImport, failure string) {
	n := x.Nodes[ref]
	b := n.Binding
	b.bound = &bound
	row := b.module
	if failure == "" {
		delete(row.Failures, b.Site.Binding)
		return
	}
	if row.Failures == nil {
		row.Failures = make(map[int]importFailure)
	}
	span := x.Files[n.Location.Path].Imports[b.Site.Import].Bindings[b.Site.Binding].Span
	row.Failures[b.Site.Binding] = importFailure{Name: b.ImportedName, Span: span, Reason: failure}
}

// NamespaceImport defers member lookup until a use supplies the name.
type NamespaceImport struct {
	Modules    []string
	Confidence Confidence
}
