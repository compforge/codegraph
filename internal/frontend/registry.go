package frontend

import (
	"path"
	"strings"
	"sync"

	"github.com/compforge/codegraph/internal/frontend/adapters"
	"github.com/compforge/codegraph/internal/frontend/ecmascript"
	"github.com/compforge/codegraph/internal/frontend/golang"
	"github.com/compforge/codegraph/internal/frontend/project"
	"github.com/compforge/codegraph/internal/frontend/python"
)

type registration struct {
	name    string
	adapter adapters.Adapter
}

// Only immutable definitions are shared across snapshots.
var registrations = []registration{
	{"go", adapters.Adapter{Extractor: golang.Extract, Organizer: golang.Adapter{}, Prepare: golang.Prepare, Describe: golang.Describe, Pipeline: golang.Pipeline}},
	{"python", adapters.Adapter{Extractor: python.Extract, Organizer: python.Adapter{}, Prepare: python.Prepare, Describe: python.Describe, Pipeline: sync.OnceValue(python.Pipeline)}},
	{"javascript", adapters.Adapter{Extractor: ecmascript.Extract, Describe: ecmascript.Describe, CompileAs: "typescript"}},
	{"typescript", adapters.Adapter{Extractor: ecmascript.Extract, Organizer: ecmascript.Adapter{}, Prepare: ecmascript.Prepare, Describe: ecmascript.Describe, Pipeline: sync.OnceValue(ecmascript.Pipeline)}},
	{"tsx", adapters.Adapter{Extractor: ecmascript.Extract, Describe: ecmascript.Describe, CompileAs: "typescript"}},
	{"gomod", adapters.Adapter{Extractor: project.Extract, Organizer: golang.ModuleOrganizer{}, Configure: golang.ConfigureModules, Describe: project.Describe}},
	{"toml", adapters.Adapter{Extractor: project.Extract, Describe: project.Describe}},
	{"json", adapters.Adapter{Extractor: project.Extract, Describe: project.Describe}},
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

// IsManifest identifies configuration inputs that must survive source filtering.
func IsManifest(name string) bool { return project.Format(name) != "" }

// Detect selects explicit SDK inputs only. Other files are still eligible
// for document and resource edges, without a speculative syntax outline.
// +link=component://docs/frontend/README.md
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
