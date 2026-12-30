package ecmascript

import (
	"io/fs"
	"path"
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/outputpaths"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"
	"github.com/buke/typescript-go-internal/v7/pkg/vfs/vfsmatch"

	"github.com/compforge/codegraph/internal/frontend/project"
	"github.com/compforge/codegraph/internal/ir"
)

// ModuleResolver indexes declarations in one snapshot. A duplicate provider
// keeps the name local while preventing an arbitrary choice of target.
type ModuleResolver struct {
	lookup   func(string) (string, bool)
	packages map[string]*packageEntry
	outputs  map[string]*outputLayout
}

func NewModuleResolver(lookup func(string) (string, bool)) ModuleResolver {
	return ModuleResolver{lookup: lookup, packages: map[string]*packageEntry{}, outputs: map[string]*outputLayout{}}
}

type packageEntry struct {
	*project.PackageJSON
	dir string
}

type outputLayout struct {
	root             string
	files            map[string]bool
	include, exclude *vfsmatch.SpecMatcher
	jsx              core.JsxEmit
}

func uniqueProvider[T any](index map[string]*T, key string, provider *T) {
	if _, seen := index[key]; seen {
		provider = nil
	}
	index[key] = provider
}

// AddImportConfig reports whether a mapping can affect earlier imports.
func (s ModuleResolver) AddImportConfig(f ir.Facts) bool {
	changed := false
	if m := f.Manifest; m != nil && m.Format == "package_json" && m.Name != "" {
		entry, _ := f.ImportConfig.(*project.PackageJSON)
		uniqueProvider(s.packages, m.Name, &packageEntry{entry, path.Dir(f.Path)})
		changed = true
	}
	if cfg, ok := f.ImportConfig.(*project.TSConfig); ok {
		base := tspath.RootedDirectoryPath(path.Join("/src", path.Dir(f.Path)))
		layout := &outputLayout{
			root: cfg.RootDir, files: map[string]bool{},
			include: vfsmatch.NewSpecMatcher(cfg.Include, base, vfsmatch.UsageFiles, tspath.CaseSensitive),
			exclude: vfsmatch.NewSpecMatcher(cfg.Exclude, base, vfsmatch.UsageExclude, tspath.CaseSensitive),
		}
		for _, src := range cfg.Files {
			layout.files[src] = true
		}
		if cfg.PreserveJSX {
			layout.jsx = core.JsxEmitPreserve
		}
		uniqueProvider(s.outputs, cfg.OutDir, layout)
		changed = true
	}
	return changed
}

// +spec=An emitted path must have one admitted source and one owning layout.
// +link=component://docs/frontend/README.md
func (s ModuleResolver) sourceForOutput(name string) string {
	if _, present := s.lookup(name); present || len(s.outputs) == 0 || !fs.ValidPath(name) {
		return ""
	}
	var layout *outputLayout
	var stem string
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		if owner, ok := s.outputs[dir]; ok {
			if owner == nil || layout != nil {
				return ""
			}
			layout = owner
			relative := strings.TrimPrefix(name, dir+"/")
			stem = path.Join(layout.root, strings.TrimSuffix(relative, path.Ext(relative)))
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
		if tspath.IsDeclarationFileName(src) || outputpaths.GetOutputExtension(src, layout.jsx) != path.Ext(name) {
			continue
		}
		if layout.files[src] || layout.matches("/src/"+src) {
			candidates = append(candidates, src)
		}
	}
	return s.uniqueSource(candidates)
}

func (l *outputLayout) matches(src string) bool {
	return l.include != nil && l.include.MatchString(src) && (l.exclude == nil || !l.exclude.MatchString(src))
}

func packageName(spec string) string {
	root, rest, _ := strings.Cut(spec, "/")
	if strings.HasPrefix(root, "@") && rest != "" {
		pkg, _, _ := strings.Cut(rest, "/")
		return root + "/" + pkg
	}
	return root
}

func (s ModuleResolver) IsExternal(name string, hasProject bool) bool {
	if strings.HasPrefix(name, "node:") {
		return true
	}
	if !hasProject || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "#") || strings.HasPrefix(name, "@/") {
		return false
	}
	_, local := s.packages[packageName(name)]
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
	entry := s.packages[pkg]
	if entry == nil || entry.PackageJSON == nil {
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
	name := path.Join(entry.dir, target)
	_, present := s.lookup(name)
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
		if lang, ok := s.lookup(p); ok && (Adapter{}).Compatible(lang) {
			if found != "" && found != p {
				return ""
			}
			found = p
		}
	}
	return found
}
