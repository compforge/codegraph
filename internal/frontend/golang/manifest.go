package golang

import (
	"path"

	"github.com/compforge/codegraph/internal/ir"
)

// CheckModules reports conflicts against the caller's original hints.
// +spec=A supplied go.mod declaration wins over conflicting caller hints, with a diagnostic.
func CheckModules(scope *ir.AnalysisScope, paths []string) []ir.Finding {
	var findings []ir.Finding
	for _, p := range paths {
		f := scope.Files[p]
		if f.Manifest == nil || f.Manifest.Format != "gomod" || f.Manifest.Name == "" {
			continue
		}
		root, name := path.Dir(p), f.Manifest.Name
		if old := scope.Resolution.GoModuleHints[root]; old != "" && old != name {
			findings = append(findings, ir.Finding{Path: p, Span: f.Manifest.NameSpan, Code: "conflicting_module_context", Reference: "supplied go.mod overrides conflicting module context", Relation: "contains"})
		}
	}
	return findings
}
