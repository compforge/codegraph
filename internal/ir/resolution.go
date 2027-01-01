package ir

import (
	"iter"
	"path"
	"strings"

	"github.com/compforge/codegraph/pkg"
)

// ModuleStatus describes resolution of a module specifier, independently of
// any individual name imported from that module. Zero means no module decision.
type ModuleStatus uint8

const (
	ModuleUnknown ModuleStatus = iota
	ModuleResolved
	ModuleExternal
	ModuleDynamic
	ModuleDeferred
	ModuleMissing
)

// +spec=A gitlink counts as a resolved boundary. A missing static target
// may become resolvable with more documents. Only discovery can say which.
// +link=component://docs/scheduler.md#根据导入事实调度
func (r ResolutionContext) ModuleStatus(f Facts, ordinal, targets int) ModuleStatus {
	switch {
	case r.ExternalImport(f.Path, ordinal):
		return ModuleExternal
	case f.Imports[ordinal].Form == FormDynamic:
		return ModuleDynamic
	case targets > 0:
		return ModuleResolved
	case r.DeferredImports[ImportID{Path: f.Path, Ordinal: ordinal}] != "":
		return ModuleDeferred
	default:
		return ModuleMissing
	}
}

// MissingModules borrows the import attributes until the batch is committed.
// +spec=Only confirmed static misses can promote a candidate. Unchecked
// imports at O0 and missing names in resolved modules do not vote.
// +link=component://docs/scheduler.md#根据导入事实调度
func (r *Result) MissingModules() iter.Seq[ImportID] {
	return missingModules(r.imports)
}

func (v View) MissingModules() iter.Seq[ImportID] { return missingModules(v.imports) }

func missingModules(imports map[string][]ModuleResolution) iter.Seq[ImportID] {
	return func(yield func(ImportID) bool) {
		for path, rows := range imports {
			for i := range rows {
				if rows[i].gap() == MissingModule && !yield(ImportID{Path: path, Ordinal: i}) {
					return
				}
			}
		}
	}
}

// Findings preserves recorded Use.FindingID positions. Module findings are
// projected once per import, even when several names share the module.
func (r *Result) Findings() iter.Seq[Finding] { return findings(r.recordedFindings, r.imports) }

func findings(recorded []Finding, imports map[string][]ModuleResolution) iter.Seq[Finding] {
	return func(yield func(Finding) bool) {
		for _, f := range recorded {
			if !yield(f) {
				return
			}
		}
		for path, rows := range imports {
			for i := range rows {
				r := &rows[i]
				if r.Status == ModuleMissing || r.Status == ModuleDynamic || r.Status == ModuleDeferred {
					if !yield(Finding{Module: r.Status, DeferredImport: r.deferredImport(), Path: path, Reference: r.Reference, Relation: "imports", Span: r.Span}) {
						return
					}
				}
				for _, failure := range r.Failures {
					if !yield(Finding{Code: "unresolved_import_binding", DeferredImport: r.deferredImport(), Path: path, Reference: failure.Name, ImportFailure: failure.Reason, Relation: "imports", Span: failure.Span}) {
						return
					}
				}
			}
		}
	}
}

type ImportKey struct {
	Document            string
	Start               int
	Path, From, Binding string
}
type ImportResolution struct {
	// ImportedNames preserves the original spellings at a supplied import
	// site. Scheduling may use them before the source is read.
	ImportedNames []string
	// ProjectWide records a manifest-backed mapping that also holds outside
	// this import site. An explicit per-use decision alone cannot set it.
	ProjectWide bool
	Targets     []string
	Confidence  Confidence
	Basis       string
}

// ModuleLookup describes a candidate path without loading its source.
// Manifest contents and opaque link boundaries are known only after admission.
type ModuleLookup func(string) ModuleFile

type ModuleFile struct {
	Present  bool
	Language string
	Manifest *Manifest
	Gitlink  bool
}

func AdmittedModules(files map[string]Facts) ModuleLookup {
	return func(name string) ModuleFile {
		f, ok := files[name]
		return ModuleFile{Present: ok, Language: f.Language, Manifest: f.Manifest, Gitlink: f.Gitlink != ""}
	}
}

// ModuleMatch contains only targets present in the snapshot. An explicit
// resolution may have candidate paths outside it, which still affect confidence.
type ModuleMatch struct {
	Documents []string
	Gitlinks  []string
}

// ModuleCache is private to growing prefixes of one request. Paths and
// import ordinals identify immutable syntax. MayAdmit only filters misses.
// +link=component://docs/resource.md#跨批次复用模块匹配
type ModuleCache struct {
	MayAdmit func(string) bool
	ByFile   map[string][]*ModuleSolution
}

// ModuleSolution retains the match and the inputs that can still change.
// An explicitly empty mapping suppresses language fallback.
type ModuleSolution struct {
	Match    ModuleMatch
	Targets  []string
	Supplied bool
	Missing  []string
}

// ExternalUses belongs to one build. Source facts remain available for navigation
// and can be rebound when the caller supplies more modules.
type ExternalUses interface {
	Import(int) bool
	CallOrigin(Call) pkg.TargetOrigin
	ReferenceOrigin(Reference, bool) pkg.TargetOrigin
	TypeRelationOrigin(TypeRelation) pkg.TargetOrigin
}

type ExternalImports map[int]bool

func (imports ExternalImports) Import(i int) bool { return imports[i] }

type ResolutionContext struct {
	// DeferredImports records visible candidates deliberately skipped by
	// import discovery. A scan alone does not admit a candidate for binding.
	DeferredImports map[ImportID]string
	// External holds per-document origin rules for this snapshot, including
	// forwarded imports learned during linking. It never enters cached Facts.
	External      map[string]ExternalUses
	Components    map[string]pkg.Component
	GoModuleHints map[string]string // Caller hints.
	Providers     ModuleProviders
	Imports       map[ImportKey]ImportResolution
}

// Owner returns the deepest component. An unowned document has no caller hints.
func (r ResolutionContext) Owner(document string) pkg.Component {
	for root := path.Dir(document); ; root = path.Dir(root) {
		if c, ok := r.Components[root]; ok {
			return c
		}
		if root == "." {
			return pkg.Component{}
		}
	}
}

func (r ResolutionContext) ExternalImport(path string, ordinal int) bool {
	e := r.External[path]
	return e != nil && e.Import(ordinal)
}

func (i Import) Key(document string) ImportKey {
	return ImportKey{Document: document, Start: i.Span.Start, Path: i.Path, From: i.From, Binding: i.Binding}
}

func (r ResolutionContext) Import(f Facts, i Import) (ImportResolution, bool) {
	v, ok := r.Imports[i.Key(f.Path)]
	return v, ok
}

// WithGoModule normalizes root shorthand and explicit module mappings once for
// both organization and binding. An explicit root mapping overrides shorthand.
func (r ResolutionContext) WithGoModule(fallback string) ResolutionContext {
	if fallback == "" || r.GoModuleHints["."] != "" {
		return r
	}
	modules := make(map[string]string, len(r.GoModuleHints)+1)
	for root, name := range r.GoModuleHints {
		modules[root] = name
	}
	modules["."] = fallback
	r.GoModuleHints = modules
	return r
}

// GoModules iterates effective Go module ownership. A supplied declaration
// shadows a hint for the same directory without modifying the caller's map.
func (r ResolutionContext) GoModules() iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for root, name := range r.Providers.goModules {
			if !yield(root, name) {
				return
			}
		}
		for root, name := range r.GoModuleHints {
			if _, declared := r.Providers.goModules[root]; !declared && !yield(root, name) {
				return
			}
		}
	}
}

// GoImportDir chooses the most specific module path. Nested module roots also
// bound ownership: a parent module cannot claim source inside a child module.
func (r ResolutionContext) GoImportDir(imported string) (string, bool) {
	root, best := "", ""
	for candidate, module := range r.GoModules() {
		if imported == module || strings.HasPrefix(imported, module+"/") {
			if len(module) > len(best) || module == best && candidate < root {
				root, best = candidate, module
			}
		}
	}
	if best == "" {
		return "", false
	}

	dir := path.Join(root, strings.TrimPrefix(strings.TrimPrefix(imported, best), "/"))
	for other := range r.GoModules() {
		if other != root && (root == "." || strings.HasPrefix(other, root+"/")) && (dir == other || strings.HasPrefix(dir, other+"/")) {
			return "", false
		}
	}
	return dir, true
}

// GoModule returns the supplied module owning dir. A nested module is an
// independent owner, not a child namespace of its enclosing filesystem module.
func (r ResolutionContext) GoModule(dir string) (root, module string, ok bool) {
	for candidate, value := range r.GoModules() {
		if candidate == "." || dir == candidate || strings.HasPrefix(dir, candidate+"/") {
			if root == "" || candidate != "." && (root == "." || len(candidate) > len(root)) {
				root, module = candidate, value
			}
		}
	}
	if root != "" {
		return root, module, true
	}
	return "", "", false
}

func GoModuleKey(root, name string) NamespaceKey {
	return NamespaceKey{Language: "go", Kind: pkg.Module, Anchor: root, Name: name}
}

// GoPackage resolves qualification and ownership against the same module.
func (r ResolutionContext) GoPackage(dir, pkg string) (string, NamespaceKey) {
	if root, name, ok := r.GoModule(dir); ok {
		suffix := dir
		if root != "." {
			suffix = strings.TrimPrefix(strings.TrimPrefix(dir, root), "/")
		}
		return path.Join(name, suffix), GoModuleKey(root, name)
	}
	return dir + ":" + pkg, NamespaceKey{}
}
