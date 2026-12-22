// Package language assembles immutable built-in adapters. Analysis contracts never import this registry.
package language

import (
	"path"
	"strings"
	"sync"

	"github.com/compforge/codegraph/internal/language/adapters"
	"github.com/compforge/codegraph/internal/language/adapters/ecmascript"
	"github.com/compforge/codegraph/internal/language/adapters/golang"
	"github.com/compforge/codegraph/internal/language/adapters/project"
	"github.com/compforge/codegraph/internal/language/adapters/python"
	"github.com/compforge/codegraph/internal/pass"
)

type registration struct {
	name    string
	adapter adapters.Adapter
}

// Only immutable definitions are shared across snapshots.
var registrations = []registration{
	{"go", adapters.Adapter{Extractor: golang.Extract, Organizer: golang.Adapter{}, Describe: golang.Describe, Passes: sync.OnceValue(golang.Passes)}},
	{"python", adapters.Adapter{Extractor: python.Extract, Organizer: python.Adapter{}, Describe: python.Describe, Passes: sync.OnceValue(python.Passes)}},
	ecmascriptRegistration("javascript"),
	ecmascriptRegistration("typescript"),
	{"tsx", adapters.Adapter{Extractor: ecmascript.Extract, Describe: ecmascript.Describe, CompileAs: "typescript"}},
	{"gomod", adapters.Adapter{Extractor: project.Extract, Organizer: project.Adapter{}, Describe: project.Describe}},
	{"toml", adapters.Adapter{Extractor: project.Extract, Describe: project.Describe}},
	{"json", adapters.Adapter{Extractor: project.Extract, Describe: project.Describe}},
}

func ecmascriptRegistration(language string) registration {
	return registration{language, adapters.Adapter{Extractor: ecmascript.Extract, Organizer: ecmascript.Adapter{}, Describe: ecmascript.Describe, Passes: sync.OnceValue(func() pass.Plan { return ecmascript.Passes(language) })}}
}
func Lookup(name string) adapters.Adapter {
	for _, r := range registrations {
		if r.name == name {
			return r.adapter
		}
	}
	return adapters.Adapter{}
}
func Registered() []string {
	var names []string
	for _, r := range registrations {
		names = append(names, r.name)
	}
	return names
}

// Detect selects explicit SDK inputs only. Other files are still eligible
// for document and resource edges, without a speculative syntax outline.
// +link=component://docs/frontend.md
func Detect(name string) string {
	switch project.Format(name) {
	case "gomod":
		return "gomod"
	case "pyproject":
		return "toml"
	case "package_json", "tsconfig":
		return "json"
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".go":
		return "go"
	case ".py", ".pyi", ".pyw":
		return "python"
	case ".ts", ".cts", ".mts":
		return "typescript"
	case ".tsx":
		return "tsx"
	case ".js", ".jsx", ".mjs", ".cjs", ".es6", ".sjs", ".njs":
		return "javascript"
	}
	return ""
}
