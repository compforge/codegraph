// Package project extracts manifest declarations and import configuration from admitted documents.
// It never opens files or evaluates package-manager configuration.
package project

import (
	"context"
	"path"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters"
	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

type Adapter struct{}

func (Adapter) Extract(ctx context.Context, f ir.Facts, tree *gts.Tree, entry grammars.LangEntry) (ir.Facts, error) {
	x := extraction{f: f, lang: tree.Language(), seen: map[string]bool{}}
	switch Format(f.Path) {
	case "gomod":
		x.f.Manifest = &ir.Manifest{Format: "gomod"}
		x.gomod(tree.RootNode())
	case "package_json":
		x.f.Manifest = &ir.Manifest{Format: "package_json"}
		x.packageJSON(tree.RootNode())
	case "pyproject":
		x.f.Manifest = &ir.Manifest{Format: "pyproject"}
		x.toml(tree.RootNode(), nil)
	}
	return x.f, ctx.Err()
}

type extraction struct {
	f    ir.Facts
	lang *gts.Language
	seen map[string]bool
}

func span(n *gts.Node) ir.Span {
	return ir.Span{Start: int(n.StartByte()), End: int(n.EndByte())}
}
func (x *extraction) issue(n *gts.Node, message string) {
	x.f.Issues = append(x.f.Issues, ir.Issue{Code: "unsupported_manifest", Subject: "document", Message: message, Span: span(n)})
}
func (x *extraction) value(key string, n *gts.Node, value string, ok bool) {
	m := x.f.Manifest
	if x.seen[key] {
		// Duplicate declarations cannot select an arbitrary module or project identity.
		x.issue(n, "duplicate manifest "+key)
		value, ok = "", false
	}
	x.seen[key] = true
	if !ok {
		x.issue(n, "manifest "+key+" requires a supported static string")
	}
	switch key {
	case "name":
		m.Name, m.NameSpan = value, span(n)
	case "version":
		m.Version, m.VersionSpan = value, span(n)
	}
}

// Format recognizes a format, not a Component or an import namespace.
func Format(name string) string {
	switch path.Base(name) {
	case "go.mod":
		return "gomod"
	case "pyproject.toml":
		return "pyproject"
	case "tsconfig.json":
		return "tsconfig"
	case "package.json":
		return "package_json"
	default:
		return ""
	}
}

func Describe(entry grammars.LangEntry) adapters.Capability {
	c := adapters.Capability{Language: entry.Name, Limitations: []string{"manifest metadata extraction applies only to go.mod, pyproject.toml and package.json", "explicit project identity, static package entries and TypeScript SDK output layouts from individual JSONC tsconfig.json files; no dependency version solving or package-manager execution", "multiline TOML metadata strings are diagnosed, not decoded"}}
	if entry.Name == "gomod" {
		c.Organizations = []string{"Module"}
		c.Relations = []string{"declares", "in_namespace"}
	}
	return c
}
