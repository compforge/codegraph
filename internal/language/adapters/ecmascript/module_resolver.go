package ecmascript

import (
	"io/fs"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
	"github.com/compforge/codegraph/internal/language/adapters/project"
)

// ModuleResolver indexes declarations in one snapshot. A duplicate provider
// keeps the name local while preventing an arbitrary choice of target.
type ModuleResolver struct {
	lookup   func(string) (string, bool)
	configs  map[string]analysis.Extension
	packages map[string]string
	outputs  map[string]string
}

func NewModuleResolver(lookup func(string) (string, bool)) ModuleResolver {
	return ModuleResolver{lookup: lookup, configs: map[string]analysis.Extension{}, packages: map[string]string{}, outputs: map[string]string{}}
}

func uniqueProvider(index map[string]string, key, file string) {
	if _, seen := index[key]; seen {
		file = ""
	}
	index[key] = file
}

func (s ModuleResolver) AddImportConfig(f analysis.Facts) {
	if m := f.Manifest; m != nil && m.Format == "package_json" && m.Name != "" {
		uniqueProvider(s.packages, m.Name, f.Path)
		s.configs[f.Path] = f.ImportConfig
	}
	if cfg, ok := f.ImportConfig.(*project.TSConfig); ok {
		dir := path.Dir(f.Path)
		opt := cfg.CompilerOptions
		if path.IsAbs(opt.OutDir) || path.IsAbs(opt.RootDir) {
			return
		}
		out := path.Join(dir, opt.OutDir)
		if !fs.ValidPath(out) || !fs.ValidPath(path.Join(dir, opt.RootDir)) {
			return
		}
		uniqueProvider(s.outputs, out, f.Path)
		s.configs[f.Path] = cfg
	}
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
func (s ModuleResolver) Resolve(from, spec string) (analysis.ImportResolution, bool) {
	target, basis := s.resolve(from, spec)
	if target == "" {
		return analysis.ImportResolution{}, false
	}
	return analysis.ImportResolution{Targets: []string{target}, Confidence: analysis.Constrained, Basis: basis}, true
}

func (s ModuleResolver) resolve(from, spec string) (string, string) {
	if strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") {
		return s.sourceForOutput(path.Join(path.Dir(from), spec)), "typescript_output"
	}
	if spec == "" || strings.HasPrefix(spec, ".") || !fs.ValidPath(spec) || strings.ContainsAny(spec, "*\\:#") {
		return "", ""
	}
	pkg := packageName(spec)
	file := s.packages[pkg]
	if file == "" {
		return "", ""
	}
	entry, ok := s.configs[file].(*project.PackageJSON)
	if !ok {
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
	name := path.Join(path.Dir(file), target)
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
