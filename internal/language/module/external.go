package module

import (
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/semantic"
)

func hasManifest(files map[string]semantic.Facts, f semantic.Facts, manifest string) bool {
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
	semantic.ExternalImports
	lexical *semantic.SymbolTable
	builtin func(string) bool
}

func ExternalUses(scope semantic.BuildScope, f semantic.Facts, manifest string, builtin func(string) bool, isExternal func(string, bool) bool) semantic.ExternalUses {
	project := hasManifest(scope.Files, f, manifest)
	ext := externalUses{ExternalImports: semantic.ExternalImports{}, lexical: f.Lexical, builtin: builtin}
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
	}
	return ext
}

func (e externalUses) isExternal(name, receiver string, span semantic.Span, space semantic.BindingSpace) bool {
	if receiver != "" {
		name, _, _ = strings.Cut(receiver, ".")
	}
	if e.lexical == nil || len(e.ExternalImports) == 0 && !e.builtin(name) {
		return false
	}
	visible := e.lexical.LookupIn(name, span, space)
	if len(visible) == 0 {
		return e.builtin(name)
	}
	return len(visible) == 1 && visible[0].Kind == "import" && e.Import(visible[0].Item.Import)
}

func (e externalUses) Call(c semantic.Call) bool {
	return e.isExternal(c.Name, c.Receiver, c.Span, semantic.ValueSpace)
}

func (e externalUses) Reference(r semantic.Reference, _ bool) bool {
	if item, ok := e.lexical.InlineImport(r.Span); ok {
		return e.Import(item.Import)
	}
	if r.BindingRoot != "" {
		return e.isExternal(r.BindingRoot, "", r.Span, r.Space())
	}
	return (!r.Member || r.Receiver != "") && e.isExternal(r.Name, r.Receiver, r.Span, r.Space())
}

func (e externalUses) TypeRelation(h semantic.TypeRelation) bool {
	return e.isExternal(h.Name, h.Module, h.Span, h.Space)
}
