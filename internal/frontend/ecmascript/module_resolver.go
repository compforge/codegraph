package ecmascript

import (
	"io/fs"
	"path"
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/outputpaths"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"

	"github.com/compforge/codegraph/internal/frontend/project"
	"github.com/compforge/codegraph/internal/ir"
)

// ModuleResolver borrows admitted configuration. Discovery and binding
// choose different source visibility through lookup.
// +link=component://docs/frontend/README.md
type ModuleResolver struct {
	scope  *ir.AnalysisScope
	lookup ir.ModuleLookup
}

func NewModuleResolver(scope *ir.AnalysisScope, lookup ir.ModuleLookup) ModuleResolver {
	return ModuleResolver{scope: scope, lookup: lookup}
}

// +spec=An emitted path must have one admitted source and one owning layout.
// +link=component://docs/frontend/README.md
func (s ModuleResolver) sourceForOutput(name string) string {
	if s.lookup(name).Present || len(s.scope.Resolution.Providers.Outputs) == 0 || !fs.ValidPath(name) {
		return ""
	}
	var layout *project.TSConfig
	var stem string
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		if owner, ok := s.scope.Resolution.Providers.Outputs[dir]; ok {
			if !owner.IsDocument() || layout != nil {
				return ""
			}
			layout = s.scope.Files[owner.Path].ImportConfig.Data.(*project.TSConfig)
			relative := strings.TrimPrefix(name, dir+"/")
			stem = path.Join(layout.RootDir, strings.TrimSuffix(relative, path.Ext(relative)))
		}
		if dir == "." {
			break
		}
	}
	if layout == nil {
		return ""
	}
	var candidates []string
	for _, ext := range tspath.SupportedTSImplementationExtensions {
		src := stem + ext
		if tspath.IsDeclarationFileName(src) || outputpaths.GetOutputExtension(src, layout.JSX) != path.Ext(name) {
			continue
		}
		if layout.Includes(src) {
			candidates = append(candidates, src)
		}
	}
	return s.uniqueSource(candidates)
}

func packageName(spec string) string {
	root, rest, _ := strings.Cut(spec, "/")
	if strings.HasPrefix(root, "@") && rest != "" {
		pkg, _, _ := strings.Cut(rest, "/")
		return root + "/" + pkg
	}
	return root
}

func (s ModuleResolver) IsExternal(imp ir.Import, hasProject bool) bool {
	name := imp.ModuleName()
	if strings.HasPrefix(name, "node:") {
		return true
	}
	if !hasProject || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "#") || strings.HasPrefix(name, "@/") {
		return false
	}
	_, local := s.scope.Resolution.Providers.Packages[packageName(name)]
	return !local
}

// Resolve proposes only configuration-derived targets. Ordinary relative
// imports and caller decisions retain their existing precedence.
func (s ModuleResolver) Resolve(from, spec string) (ir.ImportResolution, bool) {
	target, basis := s.resolve(from, spec)
	if target == "" {
		return ir.ImportResolution{}, false
	}
	return ir.ImportResolution{Targets: []string{target}, Confidence: ir.Constrained, Basis: basis, ProjectWide: !strings.HasPrefix(spec, ".")}, true
}

func (s ModuleResolver) resolve(from, spec string) (string, string) {
	if strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") {
		return s.sourceForOutput(path.Join(path.Dir(from), spec)), "typescript_output"
	}
	if spec == "" || strings.HasPrefix(spec, ".") || !fs.ValidPath(spec) || strings.ContainsAny(spec, "*\\:#") {
		return "", ""
	}
	pkg := packageName(spec)
	owner := s.scope.Resolution.Providers.Packages[pkg]
	if !owner.IsDocument() {
		return "", ""
	}
	entry, _ := s.scope.Files[owner.Path].ImportConfig.Data.(*project.PackageJSON)
	if entry == nil {
		return "", ""
	}
	sub := "."
	if spec != pkg {
		sub = "./" + strings.TrimPrefix(spec, pkg+"/")
	}
	var target string
	switch {
	case entry.Exports != nil:
		target = entry.Exports[sub]
		if !strings.HasPrefix(target, "./") {
			return "", ""
		}
	case sub != ".":
		target = sub
	case entry.Main != "" && entry.Module != "" && entry.Main != entry.Module:
		return "", ""
	default:
		target = entry.Main
		if target == "" {
			target = entry.Module
		}
		if target == "" {
			target = "index"
		}
	}
	target = strings.TrimPrefix(target, "./")
	if target == "." || !fs.ValidPath(target) || strings.ContainsAny(target, "*\\:") {
		return "", ""
	}
	name := path.Join(path.Dir(owner.Path), target)
	present := s.lookup(name).Present
	if !present {
		if source := s.sourceForOutput(name); source != "" {
			return source, "typescript_output"
		}
	}
	// Reuse extension and index rules for an entry declared relative to its manifest.
	paths := sourcePaths(name, false, !present)
	return s.uniqueSource(paths), "package_entry"
}

func (s ModuleResolver) uniqueSource(paths []string) string {
	var found string
	for _, p := range paths {
		if f := s.lookup(p); f.Present && (Adapter{}).Compatible(f.Language) {
			if found != "" && found != p {
				return ""
			}
			found = p
		}
	}
	return found
}
