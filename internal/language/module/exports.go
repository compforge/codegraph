package module

import "github.com/compforge/codegraph/internal/semantic"

// ForwardExport uses the defining document's resolved targets and confidence.
// A namespace export retains its own source item without flattening members.
func (r Rules) ForwardExport(g *semantic.Graph, key semantic.ExportKey, site semantic.ImportSite, typeOnly bool, limit int) error {
	ns := &NamespaceIndex{g.Index, r.Policy}
	f := ns.Files[key.Path]
	imp := f.Imports[site.Import]
	binding := imp.Bindings[site.Binding]
	if binding.Namespace {
		return nil
	}
	targets := ns.ModulePaths(f, imp)
	rule := semantic.ExportRule{Key: key, Confidence: ns.ImportConfidence(f, imp, len(targets)), TypeOnly: typeOnly || binding.TypeOnly}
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
