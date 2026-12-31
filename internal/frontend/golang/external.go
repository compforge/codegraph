package golang

import (
	"go/types"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// PackageIndex preserves actual local package names when an external path
// has the same basename but a different package declaration.
type PackageIndex struct {
	names   map[string][]string
	shadows map[packageNameKey]bool
}
type packageNameKey struct {
	dir, pkg, name string
	tests          bool
}

func NewPackageIndex(files map[string]ir.Facts) PackageIndex {
	packages := PackageIndex{names: map[string][]string{}, shadows: map[packageNameKey]bool{}}

	for p, f := range files {
		if f.Language != "go" || f.Package == "" {
			continue
		}
		dir := path.Dir(p)
		tests := strings.HasSuffix(p, "_test.go")
		for _, d := range f.Declarations {
			if d.Parent < 0 && d.Receiver == "" && types.Universe.Lookup(d.Name) != nil {
				packages.shadows[packageNameKey{dir, f.Package, d.Name, tests}] = true
			}
		}
		if !tests && !slices.Contains(packages.names[dir], f.Package) {
			packages.names[dir] = append(packages.names[dir], f.Package)
		}
	}
	return packages
}

type externalUses struct {
	ir.ExternalImports
	names   map[string]bool
	modeled map[string]bool
}

// +spec=Retain potentially shadowed predeclared names for the SDK without
// counting every use of int or nil as a repository lookup. Do not append
// into a shared extraction slice when new package documents arrive.
func (packages PackageIndex) References(f Facts, resolution ir.ResolutionContext) []Reference {
	if len(f.Predeclared) == 0 {
		return f.References
	}
	imports := map[string]bool{}
	for _, imp := range f.Imports {
		if imp.Alias != "" {
			imports[imp.Alias] = true
			continue
		}
		if dir, ok := resolution.GoImportDir(imp.Path); ok {
			for _, name := range packages.names[dir] {
				imports[name] = true
			}
		}
	}
	refs := slices.Clip(f.References)
	dir := path.Dir(f.Path)
	for _, r := range f.Predeclared {
		k := packageNameKey{dir: dir, pkg: f.Package, name: r.Name}
		if imports[r.Name] || packages.shadows[k] || strings.HasSuffix(f.Path, "_test.go") && packages.shadows[packageNameKey{dir, f.Package, r.Name, true}] {
			refs = append(refs, r)
		}
	}
	return refs
}

// +spec=All supplied Go modules participate, including modules other than the importing file's owner.
// +link=component://docs/backend/kinds.md
func (packages PackageIndex) ExternalUses(f Facts, resolution ir.ResolutionContext) ir.ExternalUses {
	if _, _, known := resolution.GoModule(path.Dir(f.Path)); !known {
		return nil
	}
	ext := externalUses{ExternalImports: ir.ExternalImports{}, names: map[string]bool{}}
	local := map[string]bool{}
	for i, imp := range f.Imports {
		name := imp.Alias
		if name == "" {
			name = path.Base(imp.Path)
		}
		if dir, ok := resolution.GoImportDir(imp.Path); ok {
			local[name] = true
			if imp.Alias == "" {
				for _, pkg := range packages.names[dir] {
					local[pkg] = true
				}
			}
			continue
		}
		if strings.HasPrefix(imp.Path, ".") || imp.Path == "" || belongsToModule(imp.Path, resolution) {
			continue
		}
		ext.ExternalImports[i] = true
		if name != "." && name != "_" {
			ext.names[name] = true
			if librarySignatures[imp.Path] != "" {
				if ext.modeled == nil {
					ext.modeled = make(map[string]bool)
				}
				ext.modeled[name] = true
			}
			if imp.Alias == "" {
				ext.names[packageName(imp.Path)] = true
			}
		}
	}
	if len(ext.ExternalImports) == 0 {
		return nil
	}
	for name := range local {
		delete(ext.names, name)
	}
	delete(ext.names, "")
	return ext
}

// Conventional path spellings are hints only for paths already outside the
// repository. Supplied package names and explicit aliases take precedence.
func packageName(imported string) string {
	name := path.Base(imported)
	if v, ok := strings.CutPrefix(name, "v"); ok {
		if major, err := strconv.Atoi(v); err == nil && major >= 2 {
			name = path.Base(path.Dir(imported))
		}
	}
	if strings.HasPrefix(imported, "gopkg.in/") {
		if base, v, ok := strings.Cut(name, ".v"); ok {
			if _, err := strconv.Atoi(v); err == nil {
				name = base
			}
		}
	}
	return strings.TrimPrefix(name, "go-")
}

// A path under a repository module may fail GoImportDir when it crosses
// another module's root. Keep that misconfiguration visible.
func belongsToModule(imported string, resolution ir.ResolutionContext) bool {
	for _, name := range resolution.GoModules() {
		if _, ok := ImportDir(name, imported); ok {
			return true
		}
	}
	return false
}

// A mixed set of possible receiver types may still resolve inside the snapshot.
func (e externalUses) receivers(types []*GoType) bool {
	for _, t := range types {
		// An external callable can have a locally declared result.
		// Leave that projection to the signature solver.
		if t == nil || t.Declared != nil || t.Kind == "function_ref" && e.modeled[t.Module] {
			return false
		}
		if !e.names[t.Module] && !e.receivers(t.Inputs) {
			return false
		}
	}
	return len(types) > 0
}

func (e externalUses) CallOrigin(c ir.Call) pkg.TargetOrigin {
	if e.externalCall(c) {
		return pkg.OriginExternal
	}
	return pkg.OriginUnknown
}

func (e externalUses) externalCall(c ir.Call) bool {
	if !c.Blocked {
		return e.names[c.Receiver]
	}
	for _, target := range c.Targets {
		if !e.names[target.Module] {
			return false
		}
	}
	selectors := usage(c.Extension).Methods
	for _, selector := range selectors {
		if !e.receivers(selector.receivers) {
			return false
		}
	}
	return len(c.Targets) > 0 || len(selectors) > 0
}

func (e externalUses) ReferenceOrigin(r ir.Reference, local bool) pkg.TargetOrigin {
	if e.externalReference(r, local) {
		return pkg.OriginExternal
	}
	return pkg.OriginUnknown
}

func (e externalUses) externalReference(r ir.Reference, local bool) bool {
	hints := usage(r.Extension)
	if r.Member {
		return e.receivers(hints.Receivers)
	}
	if hints.Key != nil {
		return e.names[hints.Key.Module]
	}
	if local {
		return false
	}
	if r.Receiver != "" {
		return e.names[r.Receiver]
	}
	return e.names[r.Name]
}

func (e externalUses) TypeRelationOrigin(h ir.TypeRelation) pkg.TargetOrigin {
	if e.names[h.Module] {
		return pkg.OriginExternal
	}
	return pkg.OriginUnknown
}

// +spec=Only classify a projected receiver after inference, using the
// imports of the document that supplied its type. An unavailable method
// signature may inherit its receiver origin, never a mixture of origins.
// +link=component://docs/frontend/go.md#语言能力与限制
func (m *methodIndex) externalProjection(path string, hints []*GoType) bool {
	for _, hint := range hints {
		if !hint.projected() {
			return false
		}
		for input := hint; input.projected(); input = input.Inputs[0] {
			if len(input.Inputs) != 1 {
				return false
			}
		}
		values := m.receiverValues(path, hint)
		if len(values) == 0 {
			// A method chain can lose its signature at the external boundary.
			// Keep the origin only for a single receiver, after local result
			// inference had a chance to supply a more precise type.
			if hint.Kind != "result" {
				return false
			}
			fn := hint.Inputs[0]
			if fn.Kind != "function_ref" || fn.Declared != nil || len(fn.Inputs) != 1 {
				return false
			}
			ext, ok := m.graph.Scope.Resolution.External[path].(externalUses)
			if !(ok && ext.receivers(fn.Inputs)) && !m.externalProjection(path, fn.Inputs) {
				return false
			}
			continue
		}
		for _, value := range values {
			ext, ok := m.graph.Scope.Resolution.External[value.Structural.Path].(externalUses)
			if !ok || !ext.names[typeShape(value.Structural.Shape).Module] {
				return false
			}
		}
	}
	return len(hints) > 0
}
