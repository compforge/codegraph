package tsprogram

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=The SDK can retain the input tuple while erasing the result to
// Promise<any>. Only an independently typed input at the exact slot helps.
// +link=component://docs/compiler/analysis.md#迭代与位置投影
func TestAwaitedTupleSlot(t *testing.T) {
	for _, tc := range []struct {
		name, setup, values string
		want                bool
	}{
		{"sibling", "", "missing,pending", true},
		{"current", "", "pending,missing", false},
		{"shadow", "const Promise={all(xs:unknown):any{return xs}};", "missing,pending", false},
		{"spread", "", "...missing,pending", false},
		{"nested thenable", "const raw=missing as Promise<Promise<Item>>;", "missing,raw", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "interface Item{save():void}; async function run(pending:Promise<Item>){" + tc.setup + "const [,item]=await Promise.all([" + tc.values + "]); item.save()}"
			i := strings.LastIndex(src, "item.save()")
			site := pkg.MemberSite{Path: "a.ts", Name: "save", ReceiverStartByte: i, ReceiverEndByte: i + 4, StartByte: i + 5, EndByte: i + 9}
			batch := Batch{Expressions: map[pkg.Location]Expression{}}
			project := pkg.ReceiverProject{Sources: map[string]string{"a.ts": src}}
			got, err := (Project{}).Receivers(t.Context(), project, []pkg.MemberSite{site}, &batch)
			if err != nil || (got[site].Member.Path != "") != tc.want || (len(batch.Expressions) != 0) != tc.want {
				t.Fatal(got, batch.Expressions, err)
			}
		})
	}
}
