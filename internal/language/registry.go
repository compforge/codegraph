// Package language assembles immutable built-in adapters. Analysis contracts never import this registry.
package language

import (
	"github.com/compforge/codegraph/internal/language/adapters"
	"github.com/compforge/codegraph/internal/language/adapters/ecmascript"
	"github.com/compforge/codegraph/internal/language/adapters/generic"
	"github.com/compforge/codegraph/internal/language/adapters/golang"
	"github.com/compforge/codegraph/internal/language/adapters/project"
	"github.com/compforge/codegraph/internal/language/adapters/python"
	"github.com/odvcencio/gotreesitter/grammars"
)

type registration struct {
	name    string
	adapter adapters.Adapter
}

// A compilation owns all mutable state. Adapters are shared across snapshots.
var registrations = []registration{
	{"go", adapters.Adapter{Extractor: golang.Extract, Organizer: golang.Adapter{}, Passes: golang.Passes(), Describe: golang.Describe}},
	{"python", adapters.Adapter{Extractor: python.Extract, Organizer: python.Adapter{}, Passes: python.Passes(), Describe: python.Describe}},
	ecmascriptRegistration("javascript"),
	ecmascriptRegistration("typescript"),
	ecmascriptRegistration("tsx"),
	{"gomod", adapters.Adapter{Extractor: adapters.FromTree(project.Adapter{}.Extract), Organizer: project.Adapter{}, Describe: project.Describe}},
	{"toml", adapters.Adapter{Extractor: adapters.FromTree(generic.Adapter{}.Extract), Describe: generic.Describe}},
	{"json", adapters.Adapter{Extractor: adapters.FromTree(generic.Adapter{}.Extract), Describe: generic.Describe}},
}

func ecmascriptRegistration(language string) registration {
	return registration{language, adapters.Adapter{Extractor: adapters.FromTree(ecmascript.Adapter{}.Extract), Organizer: ecmascript.Adapter{}, Passes: ecmascript.Passes(language), Describe: ecmascript.Describe}}
}
func Lookup(name string) adapters.Adapter {
	for _, r := range registrations {
		if r.name == name {
			return r.adapter
		}
	}
	return adapters.Adapter{Extractor: adapters.FromTree(generic.Adapter{}.Extract), Describe: generic.Describe}
}
func Registered() []string {
	var names []string
	for _, r := range registrations {
		names = append(names, r.name)
	}
	return names
}

// Detect delegates grammar selection and filename aliases to the upstream registry.
func Detect(name string) *grammars.LangEntry {
	return grammars.DetectLanguage(name)
}
