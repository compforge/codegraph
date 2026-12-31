package frontend

import (
	"maps"
	"slices"

	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/frontend/adapters"
	"github.com/compforge/codegraph/internal/ir"
)

type Registry func(string) adapters.Adapter

func Prepare(g *ir.Graph, plan ir.AnalysisPlan) (extension.Input, []ir.Finding) {
	return Registry(Lookup).Prepare(g, plan)
}

// +spec=Group dialects once. Apply every project configuration before
// preparing any binding environment, independently of unit name order.
// +link=component://docs/frontend/README.md
func (lookup Registry) Prepare(g *ir.Graph, plan ir.AnalysisPlan) (extension.Input, []ir.Finding) {
	g.Plan = plan
	scope := &g.Scope
	slices.Sort(scope.Names)
	groups := map[string][]string{}
	// Resolve each dialect and its compiler once for this snapshot.
	adaptersByName := map[string]adapters.Adapter{}
	adapterFor := func(name string) adapters.Adapter {
		a, ok := adaptersByName[name]
		if !ok {
			a = lookup(name)
			adaptersByName[name] = a
		}
		return a
	}
	for _, path := range scope.Names {
		lang := scope.Files[path].Language
		name := adapterFor(lang).CompileAs
		if name == "" {
			name = lang
		}
		groups[name] = append(groups[name], path)
	}

	var findings []ir.Finding
	var units []extension.Unit
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		a := adapterFor(name)
		paths := groups[name]
		if a.Configure != nil {
			findings = append(findings, a.Configure(scope, paths)...)
		}
		units = append(units, extension.Unit{Name: name, Paths: paths, Organizer: a.Organizer})
	}
	if !plan.StructureOnly {
		scope.Resolution.External = make(map[string]ir.ExternalUses)
		for i, unit := range units {
			a := adapterFor(unit.Name)
			if a.Prepare != nil {
				a.Prepare(scope, unit.Paths)
			}
			if a.Pipeline != nil {
				units[i].Pipeline = a.Pipeline()
			}
		}
	}
	return extension.Input{Graph: g, Units: units}, findings
}
