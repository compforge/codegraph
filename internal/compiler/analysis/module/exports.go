package module

import "github.com/compforge/codegraph/internal/ir"

// ForwardExport uses the defining document's resolved targets and confidence.
// A namespace export retains its own source item without flattening members.
func (r Rules) ForwardExport(g *ir.Graph, key ir.ExportKey, site ir.ImportSite, typeOnly bool, limit int) error {
	ns := &NamespaceIndex{g, r.Policy}
	f := ns.Files[key.Path]
	imp := f.Imports[site.Import]
	binding := imp.Bindings[site.Binding]
	if binding.Form == ir.FormNamespace {
		return nil
	}
	row := ns.ModuleResolution(f.Path, site.Import)
	targets := row.Match().Documents
	rule := ir.ExportRule{Key: key, Confidence: ns.ImportConfidence(f, imp, len(targets)), TypeOnly: typeOnly || binding.TypeOnly}
	if len(targets) == 0 {
		switch {
		case key.Wildcard || row.Status == ir.ModuleDynamic:
			// An unenumerated wildcard cannot prove which names exist.
			rule.Boundary = ir.ExportOpaque
		case row.Status == ir.ModuleExternal:
			rule.Boundary = ir.ExportExternal
			if e, ok := ns.Scope.Resolution.External[f.Path].(*externalUses); ok && e.environment.Modules != nil {
				rule.External = ir.ExternalSymbol{Module: imp.Path, Name: binding.Name}
			}
		default:
			rule.Boundary = ir.ExportUnavailable
		}
		return g.AddExport(rule, limit)
	}
	if binding.Form == ir.FormWildcard {
		rule.From.Wildcard = true
		rule.Exclude = "default"
	} else {
		rule.From.Name = binding.Name
	}
	for _, source := range targets {
		rule.From.Path = source
		if err := g.AddExport(rule, limit); err != nil {
			return err
		}
	}
	return nil
}
