package module

import (
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
)

func hasManifest(files map[string]analysis.Facts, f analysis.Facts, manifest string) bool {
	for dir := path.Dir(f.Path); ; dir = path.Dir(dir) {
		if files[path.Join(dir, manifest)].Manifest != nil {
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
	builtin  func(string) bool
	bindings map[string]map[analysis.Span]bool
}

func ExternalUses(scope analysis.BuildScope, f analysis.Facts, manifest string, builtin func(string) bool, isExternal func(string, bool) bool) analysis.ExternalUses {
	project := hasManifest(scope.Files, f, manifest)
	ext := externalUses{ExternalImports: analysis.ExternalImports{}, lexical: f.Lexical, builtin: builtin, bindings: map[string]map[analysis.Span]bool{}}
	for i, imp := range f.Imports {
		if _, mapped := scope.Resolution.Import(f, imp); mapped || imp.Dynamic || imp.Relative > 0 {
			continue
		}
		name := imp.Path
		if imp.From != "" {
			name = imp.From
		}
		if name == "" || strings.HasPrefix(name, ".") || !isExternal(name, project) {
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
	return ext
}

func (e externalUses) isExternal(name, receiver string, span analysis.Span) bool {
	if receiver != "" {
		name, _, _ = strings.Cut(receiver, ".")
	}
	sites := e.bindings[name]
	if e.lexical == nil || sites == nil && !e.builtin(name) {
		return false
	}
	visible := e.lexical.Lookup(name, span)
	if len(visible) == 0 {
		return e.builtin(name)
	}
	return len(visible) == 1 && visible[0].Kind == "import" && sites[visible[0].Span]
}

func (e externalUses) Call(c analysis.Call) bool {
	return e.isExternal(c.Name, c.Receiver, c.Span)
}

func (e externalUses) Reference(r analysis.Reference, _ bool) bool {
	if item, ok := e.lexical.InlineImport(r.Span); ok {
		return e.Import(item.Import)
	}
	if r.BindingRoot != "" {
		return e.isExternal(r.BindingRoot, "", r.Span)
	}
	return (!r.Member || r.Receiver != "") && e.isExternal(r.Name, r.Receiver, r.Span)
}

func (e externalUses) TypeRelation(h analysis.TypeRelation) bool {
	return e.isExternal(h.Name, h.Module, h.Span)
}
