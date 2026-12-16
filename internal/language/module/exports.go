package module

import "github.com/compforge/codegraph/internal/semantic"

// ForwardExport uses the defining document's resolved targets and confidence.
// A namespace export retains its own source item without flattening members.
func (r Rules) ForwardExport(g *semantic.Graph, key semantic.ExportKey, item semantic.ModuleItem, typeOnly bool, limit int) error {
	if item.Binding.Form == "namespace" {
		return nil
	}
	ns := &NamespaceIndex{g.Index, r.Policy}
	f := ns.Files[key.Path]
	imp := f.Imports[item.Import]
	targets := ns.ModulePaths(f, imp)
	rule := semantic.ExportRule{Key: key, Confidence: ns.ImportConfidence(f, imp, len(targets)), TypeOnly: typeOnly || item.Binding.TypeOnly}
	rule.From.Name = item.Binding.ImportedName
	if item.Binding.Form == "wildcard" {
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
