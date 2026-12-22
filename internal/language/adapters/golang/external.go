package golang

import (
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// PackageIndex preserves actual local package names when an external path
// has the same basename but a different package declaration.
type PackageIndex map[string][]string

func NewPackageIndex(files map[string]ir.Facts) PackageIndex {
	packages := PackageIndex{}

	for p, f := range files {
		if f.Language == "go" && f.Package != "" && !strings.HasSuffix(p, "_test.go") {
			dir := path.Dir(p)
			if !slices.Contains(packages[dir], f.Package) {
				packages[dir] = append(packages[dir], f.Package)
			}
		}
	}
	return packages
}

type externalUses struct {
	ir.ExternalImports
	names map[string]bool
}

// +spec=All supplied Go modules participate, including modules other than the importing file's owner.
// +link=component://docs/kinds.md
func (packages PackageIndex) ExternalUses(f Facts, resolution ir.ResolutionContext) ir.ExternalUses {
	if _, _, known := resolution.GoModule(path.Dir(f.Path)); !known {
		return nil
	}
	ext := externalUses{ir.ExternalImports{}, map[string]bool{}}
	local := map[string]bool{}
	for i, imp := range f.Imports {
		name := imp.Alias
		if name == "" {
			name = path.Base(imp.Path)
		}
		if dir, ok := resolution.GoImportDir(imp.Path); ok {
			local[name] = true
			if imp.Alias == "" {
				for _, pkg := range packages[dir] {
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
	for _, name := range resolution.GoModules {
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
		if t == nil || t.Declared != nil || !e.names[t.Module] && !e.receivers(t.Inputs) {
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

func (e externalUses) TypeRelation(h ir.TypeRelation) bool { return e.names[h.Module] }

// +spec=Only classify a projected receiver after inference, using the
// imports of the document that supplied its type. A missing projection or
// a mixture of origins cannot prove that a selector is external.
// +link=component://docs/languages.md#go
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
			return false
		}
		for _, value := range values {
			source := m.graph.Scope.Files[value.Structural.Path]
			ext, ok := source.External.(externalUses)
			if !ok || !ext.names[typeShape(value.Structural.Shape).Module] {
				return false
			}
		}
	}
	return len(hints) > 0
}
