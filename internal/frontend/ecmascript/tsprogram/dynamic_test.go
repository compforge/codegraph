package tsprogram

import (
	"slices"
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

// +case=An inferred return can carry explicit any through calls and
// immutable iteration. Recovery, implicit parameters and cycles cannot.
// +link=component://docs/static-analysis-limits.md#反序列化与显式-any
func TestInferredDynamicOrigins(t *testing.T) {
	const src = `declare function decode(s: string): any
const parse = (s: string) => decode(s)
function read() { const output = parse("raw"); return output }
function recurse() { return recurse() }
function implicit(value) { return value }
function broken() { return missing }
function invalid() { return decode(42) }
function mixed(flag: boolean) {
  if (flag) return decode("raw")
  return missing
}
function run() {
  read().name
  for (const item of read().items) item.name
  recurse().name
  implicit(1).name
  broken().name
  invalid().name
  parse(1).name
  mixed(true).name
  for (let changed of read().items) changed.name
}`
	var sites []pkg.MemberSite
	for _, expr := range []string{"read()", "item", "recurse()", "implicit(1)", "broken()", "invalid()", "parse(1)", "mixed(true)", "changed"} {
		at := strings.LastIndex(src, expr+".name")
		key := at + len(expr) + 1
		sites = append(sites, pkg.MemberSite{Path: "app.ts", Name: "name", ReceiverStartByte: at, ReceiverEndByte: key - 1, StartByte: key, EndByte: key + 4})
	}
	b := Batch{}
	_, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}, sites, &b)
	if err != nil || !slices.Equal(b.DynamicReceivers, sites[:2]) {
		t.Fatalf("dynamic sites %v, want %v, err %v", b.DynamicReceivers, sites[:2], err)
	}
}
