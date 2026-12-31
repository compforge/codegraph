package ecmascript

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// exports binds ECMAScript export items in the defining module.
// An imported local can be re-exported under another public name.
func exports(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	rules := module.Rules{Policy: Adapter{}}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		items := g.Index.ModuleItems[path]
		if len(items) == 0 {
			continue
		}
		// +spec=Exports preserve the SDK's lexical meanings. In particular,
		// a namespace containing only types cannot be queried as a value.
		// +link=component://docs/frontend/typescript.md#可见性与类型关系
		spaces := make(map[int]ir.BindingSpace)
		for _, local := range f.Lexical.Bindings {
			if local.Scope == 0 && local.Target >= 0 {
				spaces[local.Target] = local.Space
			}
		}
		imports := map[string][]ir.Ref{}
		for _, item := range items {
			if item.Owner < 0 && item.Kind == pkg.Import && item.LocalName != "" {
				imports[item.LocalName] = append(imports[item.LocalName], item.Ref)
			}
		}
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			if item.Kind != pkg.Export {
				continue
			}
			if item.IsLocalExport() {
				targets := localExportTargets(g.Index, f, item, spaces, imports)
				g.Index.RecordLocalExport(item.Ref, targets)
			}
			if item.Owner >= 0 {
				continue // A nested export belongs only to its enclosing namespace.
			}
			if err := addExportRules(g, rules, path, item, spaces, limit); err != nil {
				return err
			}
		}
	}
	return nil
}

// A named item remains navigable even if its local target is missing.
// Only an actual wildcard forwards names without declaring its own.
func addExportRules(g *ir.Graph, rules module.Rules, path string, item ir.ModuleItem, spaces map[int]ir.BindingSpace, limit int) error {
	key := ir.ExportKey{Path: path, Name: item.ExportedName, Wildcard: item.Form == ir.FormWildcard}
	if !key.Wildcard {
		if err := g.AddExport(ir.ExportRule{Key: key, Item: item.Ref}, limit); err != nil {
			return err
		}
	}
	if !item.IsLocalExport() {
		return rules.ForwardExport(g, key, item.Site, false, limit)
	}
	for _, target := range g.Index.Nodes[item.Ref].LocalExportTargets() {
		if target.IsDeclaration() {
			space := spaces[target.Declaration]
			if space == 0 {
				space = ir.ValueSpace // Directly exported expression.
			}
			if err := g.AddExport(ir.ExportRule{Key: key, Declaration: target.Ref, Space: space, TypeOnly: item.TypeOnly}, limit); err != nil {
				return err
			}
			continue
		}
		site := g.Index.Nodes[target.Ref].Binding.Site
		if err := rules.ForwardExport(g, key, site, item.TypeOnly, limit); err != nil {
			return err
		}
	}
	return nil
}

func localExportTargets(x *ir.Index, f ir.Facts, item ir.ModuleItem, spaces map[int]ir.BindingSpace, imports map[string][]ir.Ref) []ir.BindingTarget {
	owner := x.Roots[f.Path]
	if item.Owner >= 0 {
		owner = ir.DeclarationRef(f.Path, item.Owner)
	}
	var targets []ir.BindingTarget
	for _, ref := range x.Namespace(owner).Members(item.LocalName) {
		if !ref.IsDeclaration() || ref.Path != f.Path || x.IsOverloadSignature(ref) || !matchesLocalExport(f, item, ref.Declaration) {
			continue
		}
		if item.Owner < 0 && spaces[ref.Declaration] == 0 && item.NameSpan != f.Declarations[ref.Declaration].NameSpan {
			continue
		}
		targets = append(targets, ir.BindingTarget{Ref: ref, Confidence: ir.Exact})
	}
	if item.Owner < 0 {
		for _, ref := range imports[item.LocalName] {
			targets = append(targets, ir.BindingTarget{Ref: ref, Confidence: ir.Exact})
		}
	} else if ref, ok := x.LocalImport(f, item.LocalName, item.Span, ir.BothSpaces); ok {
		targets = append(targets, ir.BindingTarget{Ref: ref, Confidence: ir.Exact})
	}
	return targets
}

// +spec=An expression body has its own source identity, never a module
// binding by spelling alone. Declaration merges retain every matching part.
// +case=component://tests/semantics/value_binding_test.go
func matchesLocalExport(f ir.Facts, item ir.ModuleItem, i int) bool {
	d := f.Declarations[i]
	if d.Name != item.LocalName || d.Parent != item.Owner || d.Kind == "property" {
		return false
	}
	if f.Values != nil {
		if _, literal := f.Values.FunctionLiterals[d.Span]; literal {
			return d.NameSpan.End > d.NameSpan.Start && item.NameSpan == d.NameSpan
		}
	}
	return true
}
