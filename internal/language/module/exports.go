package module

import "github.com/compforge/codegraph/internal/ir"

// ForwardExport uses the defining document's resolved targets and confidence.
// A namespace export retains its own source item without flattening members.
func (r Rules) ForwardExport(g *ir.Graph, key ir.ExportKey, site ir.ImportSite, typeOnly bool, limit int) error {
	ns := &NamespaceIndex{g.Index, r.Policy}
	f := ns.Files[key.Path]
	imp := f.Imports[site.Import]
	binding := imp.Bindings[site.Binding]
	if binding.Namespace {
		return nil
	}
	targets := ns.ModulePaths(f, imp)
	rule := ir.ExportRule{Key: key, Confidence: ns.ImportConfidence(f, imp, len(targets)), TypeOnly: typeOnly || binding.TypeOnly}
	if len(targets) == 0 {
		switch {
		case key.Name == "" || imp.Dynamic:
			// An unenumerated wildcard cannot prove which names exist.
			rule.Boundary = ir.ExportOpaque
		case f.External != nil && f.External.Import(site.Import):
			rule.Boundary = ir.ExportExternal
			if e, ok := f.External.(*externalUses); ok && e.environment.Declarations != nil {
				rule.External = ir.ExternalSymbol{Module: imp.Path, Name: binding.Name}
			}
		default:
			rule.Boundary = ir.ExportUnavailable
		}
		return g.AddExport(rule, limit)
	}
	rule.From.Name = binding.Name
	if binding.Name == "*" {
		rule.From.Name = ""
		rule.Exclude = "default"
	}
	for _, source := range targets {
		rule.From.Path = source
		if err := g.AddExport(rule, limit); err != nil {
			return err
		}
	}
	return nil
}
