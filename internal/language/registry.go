// Package language assembles immutable built-in adapters. Analysis contracts never import this registry.
package language

import (
	"sync"

	"github.com/compforge/codegraph/internal/language/adapters"
	"github.com/compforge/codegraph/internal/language/adapters/ecmascript"
	"github.com/compforge/codegraph/internal/language/adapters/generic"
	"github.com/compforge/codegraph/internal/language/adapters/golang"
	"github.com/compforge/codegraph/internal/language/adapters/project"
	"github.com/compforge/codegraph/internal/language/adapters/python"
	"github.com/compforge/codegraph/internal/pass"
	"github.com/odvcencio/gotreesitter/grammars"
)

type registration struct {
	name    string
	adapter adapters.Adapter
	passes  func() pass.Set
}

// Build pass sets on first use so registering an adapter does not initialize
// its compiler. Only the immutable definitions are shared across snapshots.
var registrations = []registration{
	{"go", adapters.Adapter{Extractor: golang.Extract, Organizer: golang.Adapter{}, Describe: golang.Describe}, sync.OnceValue(golang.Passes)},
	{"python", adapters.Adapter{Extractor: python.Extract, Organizer: python.Adapter{}, Describe: python.Describe}, sync.OnceValue(python.Passes)},
	ecmascriptRegistration("javascript"),
	ecmascriptRegistration("typescript"),
	ecmascriptRegistration("tsx"),
	{"gomod", adapters.Adapter{Extractor: adapters.FromTree(project.Adapter{}.Extract), Organizer: project.Adapter{}, Describe: project.Describe}, nil},
	{"toml", adapters.Adapter{Extractor: adapters.FromTree(generic.Adapter{}.Extract), Describe: generic.Describe}, nil},
	{"json", adapters.Adapter{Extractor: generic.ExtractJSON, Describe: generic.Describe}, nil},
}

func ecmascriptRegistration(language string) registration {
	return registration{language, adapters.Adapter{Extractor: adapters.FromTree(ecmascript.Adapter{}.Extract), Organizer: ecmascript.Adapter{}, Describe: ecmascript.Describe}, sync.OnceValue(func() pass.Set { return ecmascript.Passes(language) })}
}
func Lookup(name string) adapters.Adapter {
	for _, r := range registrations {
		if r.name == name {
			if r.passes != nil {
				r.adapter.Passes = r.passes()
			}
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
