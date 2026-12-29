package tsprogram

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=Both actual map operands are required, including in a partially
// compiled file. A duplicated source or a recovered key is not a pair.
// +link=component://docs/compiler/analysis.md#库签名实例化
func TestTSCheckerMap(t *testing.T) {
	const head = `class A{save(){}} class B{save(){}}
async function load(k:string):Promise<Map<string,B>>{throw 0}
async function run(flag:boolean,x:ReadonlyMap<string,A>,y:Map<string,B>,z:Map<string,B>|undefined){
 const m=flag?x:`
	for _, tc := range []struct {
		name, right, key string
		count            int
		want             bool
	}{
		{"pair", "y", "'k'", 2, true},
		{"partial", "y", "'k'", 1, false},
		{"duplicate", "y", "'k'", 0, false},
		{"missing key", "y", "missing", 2, false},
		{"valid fallback", "(z ?? await load('k'))", "'k'", 2, true},
		{"missing argument", "(z ?? await load())", "'k'", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := head + tc.right + ";m.get(" + tc.key + ")?.save()}"
			start := strings.LastIndex(src, "m.get(")
			at := strings.LastIndex(src, "save()")
			site := pkg.MemberSite{Path: "a.ts", Name: "save", StartByte: at, EndByte: at + 4, ReceiverStartByte: start, ReceiverEndByte: at - 2}
			branch := func(start, end int) Projection {
				return Projection{Property: "get", Call: true, Operand: pkg.Location{Path: "a.ts", StartByte: start, EndByte: end}}
			}
			pair := []Projection{branch(len(head)-2, len(head)-1), branch(len(head), len(head)+len(tc.right))}
			if tc.count == 0 {
				pair[1] = pair[0]
			} else {
				pair = pair[:tc.count]
			}
			b := Batch{Projections: map[pkg.MemberSite][]Projection{site: pair}}
			got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"a.ts": src}}, []pkg.MemberSite{site}, &b)
			proofs := b.Evidence[site].Operands
			if err != nil || len(got) > 0 || !tc.want && len(proofs) != 0 || tc.want && len(proofs) != 2 {
				t.Fatal(got, proofs, err)
			}
			for i, proof := range proofs {
				owner := strings.Index(src, []string{"A{", "B{"}[i])
				member := owner + len("A{")
				wantClass := pkg.Location{Path: "a.ts", StartByte: owner, EndByte: owner + 1}
				wantMember := pkg.Location{Path: "a.ts", StartByte: member, EndByte: member + len("save")}
				if proof.Class != wantClass || proof.Member != wantMember {
					t.Fatalf("branch %d: %+v", i, proof)
				}
			}
		})
	}
}

// +case=Validate flow operands against the original SDK operation even
// when their standalone type has the requested method.
// +link=component://docs/compiler/analysis.md#回调返回类型
func TestTSCheckerOperands(t *testing.T) {
	const head = `class Row {save(){}}
class Service { load(){ return new Row() } }
class Custom { flatMap(f:()=>Row[]){return f()} }
function batch<T>(items:(()=>T)[]):T {throw 0}
function run(rows:Row[], flag:boolean, custom:Custom){
 `
	for _, tc := range []struct {
		name, body, receiver, value string
		input                       Projection
		ok                          bool
	}{
		{"guard", "const o=flag?{item:new Row()}:{};if(o.item)o.item.save()", "o.item", "new Row()", Projection{RequirePresent: true}, true},
		{"unguarded", "const o=flag?{item:new Row()}:{};o.item.save()", "o.item", "new Row()", Projection{RequirePresent: true}, false},
		{"method", "let s=[];s=new Service();s.load().save()", "s.load()", "new Service()", Projection{Property: "load", Call: true}, true},
		{"wrong method", "let s=[];s=new Service();s.other().save()", "s.other()", "new Service()", Projection{Property: "load", Call: true}, false},
		{"batch", "batch([()=>new Row()]).save()", "batch([()=>new Row()])", "new Row()", Projection{MapCallback: true}, true},
		{"async", "batch([async()=>new Row()]).save()", "batch([async()=>new Row()])", "new Row()", Projection{MapCallback: true}, false},
		{"flat", "rows.flatMap(()=>[new Row()])[0].save()", "rows.flatMap(()=>[new Row()])[0]", "[new Row()]", Projection{MapCallback: true, Spread: true}, true},
		{"map", "rows.map(()=>[new Row()])[0].save()", "rows.map(()=>[new Row()])[0]", "[new Row()]", Projection{MapCallback: true, Spread: true}, false},
		{"shadow", "custom.flatMap(()=>[new Row()])[0].save()", "custom.flatMap(()=>[new Row()])[0]", "[new Row()]", Projection{MapCallback: true, Spread: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := head + tc.body + "}"
			at := strings.LastIndex(src, tc.receiver+".save")
			end := at + len(tc.receiver)
			site := pkg.MemberSite{Path: "app.ts", Name: "save", ReceiverStartByte: at, ReceiverEndByte: end, StartByte: end + 1, EndByte: end + 5}
			from := strings.LastIndex(src, tc.value)
			input := tc.input
			input.Operand = pkg.Location{Path: "app.ts", StartByte: from, EndByte: from + len(tc.value)}
			b := Batch{Projections: map[pkg.MemberSite][]Projection{site: {input}}}
			got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}, []pkg.MemberSite{site}, &b)
			proofs := b.Evidence[site].Operands
			if err != nil || len(got) > 0 || (len(proofs) == 1) != tc.ok || len(proofs) > 1 || tc.ok && proofs[0].Member.StartByte != strings.Index(src, "save") {
				t.Fatalf("got %v projections %v err %v", got, proofs, err)
			}
		})
	}
}

// +case=Guards and non-null assertions expose the same declared field.
// +link=component://docs/frontend/typescript.md#局部值的来源
func TestProjectedReadNarrowing(t *testing.T) {
	const head = `interface Row { note?: string }
function read(input: Row | undefined) {
 let row
 row = input
 `
	for _, tc := range []struct {
		expr, receiver string
		want           bool
	}{
		{"row.note", "row", false},
		{"row!.note", "row!", true},
		{"if (row) row.note", "row", true},
		{"if (row) row!.note", "row!", true},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			src := head + tc.expr + "}"
			at := strings.LastIndex(src, tc.receiver)
			end := at + len(tc.receiver)
			site := pkg.MemberSite{Path: "app.ts", Name: "note", ReceiverStartByte: at, ReceiverEndByte: end, StartByte: end + 1, EndByte: end + 5}
			start := strings.LastIndex(src, "input")
			operand := pkg.Location{Path: "app.ts", StartByte: start, EndByte: start + 5}
			b := Batch{Projections: map[pkg.MemberSite][]Projection{site: {{Operand: operand}}}, PropertyUses: map[pkg.MemberSite]pkg.RelationKind{site: pkg.Reads}}
			got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}, []pkg.MemberSite{site}, &b)
			proofs := b.Evidence[site].Operands
			if err != nil || len(got) > 0 || (len(proofs) == 1) != tc.want || len(proofs) > 1 || tc.want && proofs[0].Member.StartByte != strings.Index(src, "note") {
				t.Fatalf("got %v projections %v err %v", got, proofs, err)
			}
		})
	}
}

// +case=The declaration survives either operand order and remains
// distinct from the literal even if only the update reaches a read.
// The same read cannot justify a write or a call.
// +link=component://docs/frontend/typescript.md#局部值的来源
func TestProjectedUpdate(t *testing.T) {
	const src = `interface Entry { label: string }
function read(input: Entry | undefined, change: boolean) {
  let row = input
  if (!row) return
  if (change) row = { ...row, label: "new" }
  return row.label
}`
	at := strings.Index(src, "row.label")
	site := pkg.MemberSite{Path: "app.ts", Name: "label", ReceiverStartByte: at, ReceiverEndByte: at + 3, StartByte: at + 4, EndByte: at + 9}
	operand := func(text string) Projection {
		start := strings.LastIndex(src, text)
		return Projection{Operand: pkg.Location{Path: "app.ts", StartByte: start, EndByte: start + len(text)}}
	}
	first, update := operand("input"), operand(`{ ...row, label: "new" }`)
	for _, inputs := range [][]Projection{{first, update}, {update, first}, {update}} {
		for _, use := range []pkg.RelationKind{pkg.Reads, pkg.Writes, pkg.Calls} {
			b := Batch{Projections: map[pkg.MemberSite][]Projection{site: inputs}, PropertyUses: map[pkg.MemberSite]pkg.RelationKind{site: use}}
			got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}, []pkg.MemberSite{site}, &b)
			proofs := b.Evidence[site].Operands
			if err != nil || len(got) > 0 || use != pkg.Reads && len(inputs) > 1 && len(proofs) != 0 {
				t.Fatalf("%s: got %v, projections %v, err %v", use, got, proofs, err)
			}
			if use != pkg.Reads {
				if b.Evidence[site].Declaration.Path != "" {
					t.Fatalf("%s acquired a declaration from a read", use)
				}
				continue
			}
			if len(proofs) != len(inputs) || b.Evidence[site].Declaration.StartByte != strings.Index(src, "label") {
				t.Fatalf("expected one field and %d operands, got %v %v", len(inputs), b.Evidence[site].Declaration, proofs)
			}
			for i, input := range inputs {
				want := strings.Index(src, "label")
				if input == update {
					want = strings.LastIndex(src, "label:")
				}
				if proofs[i].Member.StartByte != want {
					t.Fatalf("operand %v: lost original field at %d: %v", input, want, proofs)
				}
			}
		}
	}
}

// +case=Reaching operands can agree on a callback signature without
// identifying a function to invoke. Operand order cannot break a tie.
// +link=component://docs/frontend/typescript.md#被调用成员的声明
func TestProjectedCallbackSignature(t *testing.T) {
	for _, replacement := range []string{"Hooks", "Other"} {
		src := `interface Hooks { start?: () => void }
interface Other { start?: () => void }
function run(first: Hooks, next: ` + replacement + `, swap: boolean) {
  let active = first
  if (swap) active = next
  active.start?.()
}`
		at := strings.LastIndex(src, "active")
		name := strings.LastIndex(src, "start")
		site := pkg.MemberSite{Path: "app.ts", Name: "start", ReceiverStartByte: at, ReceiverEndByte: at + len("active"), StartByte: name, EndByte: name + len("start")}
		operand := func(id string) Projection {
			pos := strings.LastIndex(src, id)
			return Projection{Operand: pkg.Location{Path: site.Path, StartByte: pos, EndByte: pos + len(id)}}
		}
		first, next := operand("first"), operand("next")
		for _, inputs := range [][]Projection{{first, next}, {next, first}} {
			batch := Batch{Projections: map[pkg.MemberSite][]Projection{site: inputs}, PropertyUses: map[pkg.MemberSite]pkg.RelationKind{site: ir.CallTargetUse}}
			got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{site.Path: src}}, []pkg.MemberSite{site}, &batch)
			if err != nil || len(got) != 0 {
				t.Fatal(got, err)
			}
			member := batch.Evidence[site].Declaration
			ok := member.Path != ""
			if replacement == "Other" {
				if ok || len(batch.Evidence[site].Operands) != 0 {
					t.Fatalf("different declarations merged: %v", inputs)
				}
			} else if !ok || member.StartByte != strings.Index(src, "start") || len(batch.Evidence[site].Operands) != 2 {
				t.Fatalf("lost common signature for %v: %v", inputs, member)
			}
		}
	}
}

// +case=The member comes from the narrowed receiver only if every
// reaching operand supplies the same union. A missing store blocks it.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestNarrowedFieldOperands(t *testing.T) {
	const src = `interface Draft { kind: "draft"; text: string }
type Entry = Draft | { kind: "empty" }
function edit(items: Entry[], retry: boolean) {
  let item = items[0]
  if (retry) item = items[1]
  if (item.kind === "draft") item.text += "!"
}`
	at := strings.LastIndex(src, "item.text")
	site := pkg.MemberSite{Path: "edit.ts", Name: "text", ReceiverStartByte: at, ReceiverEndByte: at + len("item"), StartByte: at + len("item."), EndByte: at + len("item.text")}
	input := func(name string) Projection {
		pos := strings.Index(src, name)
		return Projection{Operand: pkg.Location{Path: site.Path, StartByte: pos, EndByte: pos + len(name)}}
	}
	first, next := input("items[0]"), input("items[1]")
	for _, tc := range []struct {
		inputs []Projection
		want   bool
	}{
		{[]Projection{first, next}, true},
		{[]Projection{next, first}, true},
		{[]Projection{first, {}}, false},
		{nil, false},
	} {
		batch := Batch{Projections: map[pkg.MemberSite][]Projection{site: tc.inputs}, PropertyUses: map[pkg.MemberSite]pkg.RelationKind{site: ir.ReadWriteUse}}
		got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{site.Path: src}}, []pkg.MemberSite{site}, &batch)
		proofs := batch.Evidence[site].PropertyOrigins
		_, projected := batch.Projections[site]
		if err != nil || len(got) != 0 || len(batch.Evidence[site].Operands) != 0 || !projected {
			t.Fatalf("inputs %v: unexpected receiver %v, error %v", tc.inputs, got, err)
		}
		if !tc.want {
			if len(proofs) != 0 {
				t.Fatalf("incomplete inputs %v yielded field evidence %v", tc.inputs, proofs)
			}
			continue
		}
		if len(proofs) != 1 || proofs[0].Member.StartByte != strings.Index(src, "text") {
			t.Fatalf("inputs %v: field proofs %v, projected %t", tc.inputs, proofs, projected)
		}
	}
}
