package tsprogram

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Unrelated writes cost one file scan even when many receivers need
// narrowing. An interrupted scan cannot publish a partial set of answers.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestNarrowingWriteBudget(t *testing.T) {
	const count = 64
	source := "interface Entry { value: string }\n"
	var sites []pkg.MemberSite
	for i := 0; i < 12; i++ {
		source += fmt.Sprintf("function read%d(x?: Entry) { if (x) return ", i)
		start := len(source)
		sites = append(sites, pkg.MemberSite{
			Path: "app.ts", Name: "value", ReceiverStartByte: start, ReceiverEndByte: start + 1,
			StartByte: start + 2, EndByte: start + 7,
		})
		source += "x.value }\n"
	}
	exhausted := errors.New("exhausted")
	run := func(writes, limit int) int {
		t.Helper()
		src := source + "function update(x: number) {" + strings.Repeat("x++;", writes) + "}"
		project := pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}
		steps := 0
		b := Batch{Queries: Queries{Charge: func(n int) error {
			steps += n
			if limit > 0 && steps > limit {
				return exhausted
			}
			return nil
		}}}
		got, err := (Project{}).Receivers(t.Context(), project, sites, &b)
		if limit > 0 {
			if !errors.Is(err, exhausted) || len(got) != 0 || b.Evidence != nil {
				t.Fatalf("interrupted lookup: steps=%d got=%v err=%v", steps, got, err)
			}
			return steps
		}
		if err != nil || len(got) != len(sites) {
			t.Fatalf("steps=%d results=%d err=%v", steps, len(got), err)
		}
		for _, site := range sites {
			if got[site].Member.StartByte != strings.Index(source, "value") {
				t.Errorf("site=%v member=%v", site, got[site].Member)
			}
		}
		return steps
	}
	base := run(0, 0)
	if extra := run(count, 0) - base; extra != count {
		t.Fatalf("%d unrelated writes cost %d additional steps across %d reads", count, extra, len(sites))
	}
	run(count, count/2)
}
