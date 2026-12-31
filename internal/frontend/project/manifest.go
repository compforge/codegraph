// Package project extracts manifest declarations and import configuration from admitted documents.
// It never opens files or evaluates package-manager configuration.
package project

import (
	"context"
	"fmt"
	"path"
	"time"

	"github.com/compforge/codegraph/internal/frontend/adapters"
	"github.com/compforge/codegraph/internal/ir"
)

func Extract(ctx context.Context, f ir.Facts, budget time.Duration) (ir.Facts, error) {
	format := Format(f.Path)
	if format == "tsconfig" {
		return ExtractTSConfig(ctx, f, budget)
	}
	parseCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if err := parseCtx.Err(); err != nil {
		return f, err
	}
	f.Manifest = &ir.Manifest{Format: format}
	x := extraction{f: f, seen: map[string]bool{}}
	var err error
	switch format {
	case "gomod":
		err = x.gomod()
	case "pyproject":
		err = x.toml()
	case "package_json":
		err = x.packageJSON()
	}
	if parseCtx.Err() != nil {
		return f, parseCtx.Err()
	}
	if err != nil {
		return f, fmt.Errorf("parse %s: %w", f.Path, err)
	}
	if name := x.f.Manifest.Name; name != "" {
		switch format {
		case "gomod":
			x.f.Namespace = ir.GoModuleKey(path.Dir(f.Path), name).Declare(name, x.f.Manifest.NameSpan, "source_manifest")
			x.f.ImportConfig = &ir.ImportConfig{Kind: ir.GoModuleProvider, Key: name}
		case "package_json":
			x.f.ImportConfig = &ir.ImportConfig{Kind: ir.PackageProvider, Key: name, Data: x.pkg}
		}
	}
	return x.f, nil
}

type extraction struct {
	pkg  *PackageJSON
	f    ir.Facts
	seen map[string]bool
}

func (x *extraction) issue(at ir.Span, message string) {
	x.f.Issues = append(x.f.Issues, ir.Issue{Code: "unsupported_manifest", Subject: "document", Message: message, Span: at})
}
func (x *extraction) value(key string, n ir.Span, value string, ok bool) {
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
		m.Name, m.NameSpan = value, n
	case "version":
		m.Version, m.VersionSpan = value, n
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

func Describe(language string) adapters.Capability {
	c := adapters.Capability{Language: language, Limitations: []string{"manifest metadata extraction applies only to go.mod, pyproject.toml and package.json", "explicit project identity, static package entries and TypeScript SDK output layouts from individual JSONC tsconfig.json files; no dependency version solving or package-manager execution", "multiline TOML metadata strings are diagnosed, not decoded"}}
	if language == "gomod" {
		c.Organizations = []string{"Module"}
		c.Relations = []string{"declares", "in_namespace"}
	}
	return c
}
