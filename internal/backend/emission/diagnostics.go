package emission

import (
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// ExtractionDiagnostic preserves source issues for both detached facts and graph reports.
func ExtractionDiagnostic(f ir.Facts, issue ir.Issue) pkg.Diagnostic {
	d := pkg.Diagnostic{Code: issue.Code, Message: issue.Message, Subject: pkg.DiagnosticSubject(issue.Subject),
		Relation: pkg.RelationKind(issue.Relation), Location: Location(f.SourceFile(), issue.Span)}
	switch {
	case strings.HasPrefix(issue.Code, "unsupported_"):
		d.Resolution = pkg.Resolution{Origin: pkg.OriginUnknown, Status: pkg.StatusUnsupported}
	case issue.Code == "dynamic_import":
		d.Resolution = pkg.Resolution{Origin: pkg.OriginUnknown, Status: pkg.StatusDynamic}
	}
	return d
}

// FindingDiagnostic maps unresolved semantic uses to the public relation vocabulary.
// +spec=Internal use kinds must never escape through diagnostics.
func FindingDiagnostic(f ir.Facts, finding ir.Finding) pkg.Diagnostic {
	// Module resolution is an IR fact. Keep the public diagnostic vocabulary
	// independent from the scheduler's use of that fact.
	switch finding.Module {
	case ir.ModuleDynamic:
		finding.Code, finding.ImportFailure = "unresolved_import", "dynamic_specifier"
	case ir.ModuleMissing, ir.ModuleDeferred:
		finding.Code = "unresolved_import"
	}
	kind := pkg.RelationKind(finding.Relation)
	if !kind.IsPublic() {
		switch kind {
		case ir.CallTargetUse:
			kind = pkg.Calls
		case ir.NameUse, ir.CompositeKeyUse:
			kind = pkg.Reads
		case ir.ReadWriteUse:
			kind = pkg.Writes
		default:
			kind = ""
		}
	}
	if finding.Status == "" {
		finding.Resolution = pkg.Resolution{Origin: pkg.OriginUnknown, Status: pkg.StatusUnresolved}
	}
	return pkg.Diagnostic{
		Resolution: finding.Resolution, Code: finding.Code, Message: finding.Reference,
		Reason: finding.Reason, ImportFailure: finding.ImportFailure, DeferredImport: finding.DeferredImport,
		Subject: pkg.RelationsSubject, Relation: kind, Location: Location(f.SourceFile(), finding.Span),
	}
}
