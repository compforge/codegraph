package ir

import (
	"maps"
	"path"
)

// ImportConfig identifies a module provider declared by a single document.
// The owning frontend interprets its detached configuration.
type ImportConfig struct {
	Kind ProviderKind
	Key  string
	Data Extension
}

type ProviderKind uint8

const (
	GoModuleProvider ProviderKind = iota + 1
	PackageProvider
	OutputProvider
)

// ModuleProviders indexes configuration documents independently of the
// lookup used to find source files.
// +spec=An ambiguous key keeps a zero reference. The name remains local
// but cannot choose one of the competing document providers.
// +link=component://docs/ir/README.md#事实的生命周期
type ModuleProviders struct {
	goModules map[string]string
	Packages  map[string]Ref
	Outputs   map[string]Ref
}

func registerProvider(providers *map[string]Ref, key string, ref Ref) {
	if *providers == nil {
		*providers = make(map[string]Ref)
	}
	if prior, ok := (*providers)[key]; ok && prior != ref {
		ref = Ref{}
	}
	(*providers)[key] = ref
}

func (p *ModuleProviders) register(ref Ref, cfg *ImportConfig) {
	if cfg == nil {
		return
	}
	switch cfg.Kind {
	case GoModuleProvider:
		if p.goModules == nil {
			p.goModules = make(map[string]string)
		}
		p.goModules[path.Dir(ref.Path)] = cfg.Key
	case PackageProvider:
		registerProvider(&p.Packages, cfg.Key, ref)
	case OutputProvider:
		registerProvider(&p.Outputs, cfg.Key, ref)
	}
}

func (p ModuleProviders) clone() ModuleProviders {
	return ModuleProviders{goModules: maps.Clone(p.goModules), Packages: maps.Clone(p.Packages), Outputs: maps.Clone(p.Outputs)}
}
