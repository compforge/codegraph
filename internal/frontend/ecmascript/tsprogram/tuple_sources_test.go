package tsprogram

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=The SDK merges compatible promise types, but the selected slot
// still identifies both cache outcomes. A failed invocation proves neither.
// +link=component://docs/frontend/typescript.md#局部值的来源
func TestTupleCacheOrigins(t *testing.T) {
	for _, tc := range []struct {
		rhs   string
		valid bool
	}{
		{"fetchRow(1)", true},
		{"fetchRow()", false},
		{"fetchRow('x')", false},
		{"missing()", false},
	} {
		t.Run(tc.rhs, func(t *testing.T) {
			src := `class A{save(){}}
class B{save(){}}
function fetchRow(k:number):Promise<B>{throw 0}
class C{
 #cache?:Promise<A>
 async run(){const [v]=await Promise.all([this.#cache??=` + tc.rhs + `]);v.save()}
}`
			i := strings.LastIndex(src, "v.save")
			site := pkg.MemberSite{Path: "a.ts", Name: "save", ReceiverStartByte: i, ReceiverEndByte: i + 1, StartByte: i + 2, EndByte: i + 6}
			batch := Batch{Expressions: map[pkg.Location]Expression{}}
			actual, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"a.ts": src}}, []pkg.MemberSite{site}, &batch)
			if err != nil {
				t.Fatal(err)
			}
			proofs := batch.Evidence[site].Operands
			if len(actual) > 0 || !tc.valid && len(proofs) > 0 {
				t.Fatal(actual, proofs)
			}
			if !tc.valid {
				return
			}
			operands := batch.Projections[site]
			if len(proofs) != 2 || len(operands) != 2 {
				t.Fatal(operands, proofs)
			}
			for j, name := range []string{"this.#cache", tc.rhs} {
				span := operands[j].Operand
				if span.Path != "a.ts" || src[span.StartByte:span.EndByte] != name || proofs[j].Member.Path != "a.ts" || proofs[j].Member.StartByte != strings.Index(src, []string{"A{save", "B{save"}[j])+2 {
					t.Fatal(operands, proofs)
				}
			}
		})
	}
}
