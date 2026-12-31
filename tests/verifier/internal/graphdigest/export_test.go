package graphdigest

import (
	"testing"
	"time"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Changing the solver's work alone preserves the digest. A different
// diagnostic at the same site changes it even when the count stays fixed.
// +link=component://docs/verifier/corpus.md#分析级别与增量补料基准
func TestDigest(t *testing.T) {
	var export Export
	report := analysis.GraphReport{Diagnostics: []pkg.Diagnostic{{Code: "missing_module"}}}
	digest := func() string {
		t.Helper()
		sum, err := export.Digest(report)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	original := digest()
	report.Analysis.FlowSteps++
	report.Analysis.TypeSteps++
	report.Analysis.Duration += time.Second
	if digest() != original {
		t.Fatal("execution statistics changed the digest")
	}
	report.Diagnostics[0].Code = "unresolved_reference"
	if digest() == original {
		t.Fatal("diagnostic change went undetected")
	}
	report.Diagnostics[0].Code = "missing_module"
	report.Remarks.Passed++
	if digest() == original {
		t.Fatal("remark change went undetected")
	}
}
