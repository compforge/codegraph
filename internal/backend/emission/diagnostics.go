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

// GapDiagnostic maps unresolved semantic uses to the public relation vocabulary.
// +spec=Internal use kinds must never escape through diagnostics.
func GapDiagnostic(f ir.Facts, gap ir.Gap) pkg.Diagnostic {
	// Module resolution is an IR fact. Keep the public diagnostic vocabulary
	// independent from the scheduler's use of that fact.
	switch gap.Module {
	case ir.ModuleDynamic:
		gap.Code, gap.ImportFailure = "unresolved_import", "dynamic_specifier"
	case ir.ModuleMissing:
		gap.Code = "unresolved_import"
	}
	kind := pkg.RelationKind(gap.Relation)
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
	if gap.Status == "" {
		gap.Resolution = pkg.Resolution{Origin: pkg.OriginUnknown, Status: pkg.StatusUnresolved}
	}
	return pkg.Diagnostic{
		Resolution: gap.Resolution, Code: gap.Code, Message: gap.Reference,
		Reason: gap.Reason, ImportFailure: gap.ImportFailure,
		Subject: pkg.RelationsSubject, Relation: kind, Location: Location(f.SourceFile(), gap.Span),
	}
}
