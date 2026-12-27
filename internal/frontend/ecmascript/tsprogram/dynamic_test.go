package tsprogram

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=The signature selected at the call matters even for a shadowed standard name.
func TestDynamicReceivers(t *testing.T) {
	const src = `
declare function decode(s:string): any
function read(raw:string, JSON: {parse(s:string): {name:string}}, unresolved:Missing) {
 const result = decode(raw)
 let changed = decode(raw)
 changed = unresolved
 result.detail.name
 JSON.parse(raw).name
 unresolved.name
 changed.name
 decode(123).name
}`
	p := pkg.ReceiverProject{Sources: map[string]string{"main.ts": src}}
	var sites []pkg.MemberSite
	for _, expr := range []string{"result.detail", "JSON.parse(raw)", "unresolved", "changed", "decode(123)"} {
		start := strings.Index(src, expr+".name")
		key := start + len(expr) + 1
		sites = append(sites, pkg.MemberSite{Path: "main.ts", Name: "name", ReceiverStartByte: start, ReceiverEndByte: key - 1, StartByte: key, EndByte: key + 4})
	}
	b := Batch{}
	if _, err := (Project{}).Receivers(t.Context(), p, sites, &b); err != nil {
		t.Fatal(err)
	}
	if len(b.DynamicReceivers) != 1 || b.DynamicReceivers[0] != sites[0] {
		t.Fatalf("dynamic receivers: %+v", b.DynamicReceivers)
	}
}
