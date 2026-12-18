package module

import (
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

func hasManifest(files map[string]ir.Facts, f ir.Facts, manifest string) bool {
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
	ir.ExternalImports
	lexical   *ir.SymbolTable
	builtin   func(string) bool
	values    *ir.ValueFlow
	library   ir.Library
	receivers map[ir.Span]ir.Span
}

func ExternalUses(scope ir.BuildScope, f ir.Facts, manifest string, builtin func(string) bool, isExternal func(string, bool) bool, library ir.Library) ir.ExternalUses {
	project := hasManifest(scope.Files, f, manifest)
	ext := externalUses{ExternalImports: ir.ExternalImports{}, lexical: f.Lexical, builtin: builtin, values: f.Values, library: library, receivers: f.MemberReceivers}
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

func (e externalUses) isExternal(name, receiver string, span ir.Span, space ir.BindingSpace) bool {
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

// +spec=A library call can yield a repository value. Keep the call itself
// external while admitting selectors on its result for type-directed lookup.
// +link=component://docs/analysis.md#库签名实例化
func (e externalUses) onLibraryResult(selector ir.Span) bool {
	if e.values == nil {
		return false
	}
	projected := false
	at := e.receivers[selector]
	for at.End > at.Start {
		expr := e.values.Values[at]
		switch expr.Op {
		case ir.IndexedValue, ir.ElementValue:
			projected = true
		case ir.MethodResult:
			if root := e.values.Values[expr.Input]; root.Op == ir.IntrinsicValue {
				result := e.library.Types[root.Intrinsic].Methods[expr.Name].Result()
				return projected && wrappedBy(result, ir.ArrayLayer)
			}
			result := e.library.Array.Methods[expr.Name].Result()
			if result.Parameter.Model && len(result.Layers) == 0 {
				projected = true
			}
		case ir.AliasValue, ir.MemberValue:
		default:
			return false
		}
		if expr.Input.End <= expr.Input.Start || expr.Input.End-expr.Input.Start >= at.End-at.Start {
			break
		}
		at = expr.Input
	}
	return false
}

func (e externalUses) Call(c ir.Call) bool {
	return e.isExternal(c.Name, c.Receiver, c.Span, ir.ValueSpace) && !e.onLibraryResult(c.NameSpan)
}

func (e externalUses) Reference(r ir.Reference, _ bool) bool {
	if item, ok := e.lexical.InlineImport(r.Span); ok {
		return e.Import(item.Import)
	}
	if r.BindingRoot != "" {
		return e.isExternal(r.BindingRoot, "", r.Span, r.Space())
	}
	return (!r.Member || r.Receiver != "") && e.isExternal(r.Name, r.Receiver, r.Span, r.Space()) && !e.onLibraryResult(r.Span)
}

func (e externalUses) TypeRelation(h ir.TypeRelation) bool {
	return e.isExternal(h.Name, h.Module, h.Span, h.Space)
}
