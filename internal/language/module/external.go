package module

import (
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
)

// ImportScope records package names and source roots supplied by this snapshot.
// Partial inputs without a project boundary keep their unresolved imports.
type ImportScope struct {
	python, packages map[string]bool
	files            map[string]analysis.Facts
}

func NewImportScope(files map[string]analysis.Facts) ImportScope {
	s := ImportScope{map[string]bool{}, map[string]bool{}, files}
	for p, f := range files {
		if m := f.Manifest; m != nil && m.Format == "package_json" && m.Name != "" {
			s.packages[m.Name] = true
		}
		if f.Gitlink != "" {
			root, _, _ := strings.Cut(p, "/")
			s.python[root] = true
		}
		if f.Language == "python" {
			s.python[strings.TrimSuffix(path.Base(p), path.Ext(p))] = true
			for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
				s.python[path.Base(dir)] = true
			}
		}
	}
	return s
}

func (s ImportScope) project(f analysis.Facts) bool {
	manifest := "package.json"
	if f.Language == "python" {
		manifest = "pyproject.toml"
	}
	for dir := path.Dir(f.Path); ; dir = path.Dir(dir) {
		if s.files[path.Join(dir, manifest)].Manifest != nil {
			return true
		}
		if dir == "." {
			return false
		}
	}
}

type externalUses struct {
	analysis.ExternalImports
	lexical  *analysis.SymbolTable
	bindings map[string]map[analysis.Span]bool
}

func (s ImportScope) ExternalUses(f analysis.Facts, resolution analysis.ResolutionContext) analysis.ExternalUses {
	project := s.project(f)
	ext := externalUses{analysis.ExternalImports{}, f.Lexical, map[string]map[analysis.Span]bool{}}
	for i, imp := range f.Imports {
		if _, mapped := resolution.Import(f, imp); mapped || !s.outside(f, imp, project) {
			continue
		}
		ext.ExternalImports[i] = true
		for _, b := range imp.Bindings {
			if b.ReExport || b.Local == "" {
				continue
			}
			if ext.bindings[b.Local] == nil {
				ext.bindings[b.Local] = map[analysis.Span]bool{}
			}
			ext.bindings[b.Local][b.Span] = true
		}
	}
	if len(ext.ExternalImports) == 0 {
		return nil
	}
	return ext
}

func (s ImportScope) outside(f analysis.Facts, imp analysis.Import, project bool) bool {
	name := imp.Path
	if imp.From != "" {
		name = imp.From
	}
	if imp.Dynamic || imp.Relative > 0 || name == "" || strings.HasPrefix(name, ".") {
		return false
	}
	if f.Language == "python" {
		root, _, _ := strings.Cut(name, ".")
		return project && !s.python[root]
	}
	if strings.HasPrefix(name, "node:") {
		return true
	}
	if !project {
		return false
	}
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, "#") || strings.HasPrefix(name, "@/") {
		return false
	}
	root, rest, _ := strings.Cut(name, "/")
	if strings.HasPrefix(root, "@") && rest != "" {
		pkg, _, _ := strings.Cut(rest, "/")
		root += "/" + pkg
	}
	return !s.packages[root]
}

func (e externalUses) imported(name, receiver string, span analysis.Span) bool {
	if receiver != "" {
		name = receiver
	}
	sites := e.bindings[name]
	if sites == nil || e.lexical == nil {
		return false
	}
	visible := e.lexical.Lookup(name, span)
	return len(visible) == 1 && visible[0].Kind == "import" && sites[visible[0].Span]
}

func (e externalUses) Call(c analysis.Call) bool {
	return e.imported(c.Name, c.Receiver, c.Span)
}

func (e externalUses) Reference(r analysis.Reference) bool {
	return (!r.Member || r.Receiver != "") && e.imported(r.Name, r.Receiver, r.Span)
}

func (e externalUses) TypeRelation(h analysis.TypeRelation) bool {
	return e.imported(h.Name, h.Module, h.Span)
}
