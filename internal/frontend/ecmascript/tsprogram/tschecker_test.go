package tsprogram

import (
	"errors"
	"strings"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Only the explicit never field is a witness of exclusion.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestExclusiveFieldGuard(t *testing.T) {
	for _, tc := range []struct {
		optional string
		want     bool
	}{
		{"never", true},
		{"false", false},
		{"undefined", false},
		{"Missing", false},
	} {
		t.Run(tc.optional, func(t *testing.T) {
			src := `interface Full { preview: true; title: string }
interface Empty { preview?: ` + tc.optional + `; caption: string }
function show(page: Full | Empty) {
  if (page.preview) return page.title
}`
			at := strings.LastIndex(src, "page.title")
			site := pkg.MemberSite{Path: "app.ts", Name: "title", ReceiverStartByte: at, ReceiverEndByte: at + 4, StartByte: at + 5, EndByte: at + 10}
			b := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{site: pkg.Reads}}
			got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}, []pkg.MemberSite{site}, &b)
			proof, ok := got[site]
			if err != nil || ok != tc.want || len(b.Evidence) != 0 || ok && proof.Member.StartByte != strings.Index(src, "title") {
				t.Fatalf("got %v, projections %v, err %v", got, b.Evidence, err)
			}
		})
	}
}

// +case=Class primitive contradictions and a second lexical binding
// never use a sibling guard. Independent reads in that file still bind.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func TestTSCheckerNarrowing(t *testing.T) {
	const src = `class Row{save(){}}
export function run(row:Row, flag:boolean) {
 const x=flag?{first:row, second:row}:{}
 const item=x.first
 if(item){const item=x.second; item.save()}
 if(typeof row==="string") row.save()
 row.save()
}`
	var sites []pkg.MemberSite
	for _, before := range []string{"item.save", "row.save", "\n row.save"} {
		start := strings.Index(src, before) + strings.Index(before, ".")
		recv := start - 3
		if before == "item.save" {
			recv--
		}
		sites = append(sites, pkg.MemberSite{Path: "input.ts", Name: "save", ReceiverStartByte: recv, ReceiverEndByte: start, StartByte: start + 1, EndByte: start + 5})
	}
	got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"input.ts": src}}, sites, nil)
	if err != nil || len(got) != 1 || got[sites[2]].Member.StartByte != strings.Index(src, "save") {
		t.Fatalf("sites=%v got=%v err=%v", sites, got, err)
	}
}

// +case=A missing import on one declaration of a generic ancestor defeats
// exclusion. Supplying that module restores the exact method declaration.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestTSCheckerInheritedPresence(t *testing.T) {
	const src = `import type {Base} from "./base"
class Row {save(){}}
class Other {save(){}}
interface Entry extends Base<string> {value:Other}
function run(x:Entry|{size:number;value:Row}) {
 if ("size" in x) x.value.save()
}`
	const base = `import type {Extra} from "./extra"
interface Known<T> {key:T}
export interface Base<T> extends Known<T> {}
export interface Base<T> extends Extra {}`
	at := strings.Index(src, "x.value.save")
	site := pkg.MemberSite{Path: "use.ts", Name: "save", ReceiverStartByte: at, ReceiverEndByte: at + len("x.value"), StartByte: at + len("x.value."), EndByte: at + len("x.value.save")}
	project := pkg.ReceiverProject{Sources: map[string]string{"use.ts": src, "base.ts": base}}
	run := func() (map[pkg.MemberSite]pkg.ReceiverType, error) {
		return (Project{}).Receivers(t.Context(), project, []pkg.MemberSite{site}, nil)
	}
	if got, err := run(); err != nil || len(got) != 0 {
		t.Fatalf("missing ancestor: %v, %v", got, err)
	}
	project.Sources["extra.ts"] = "export interface Extra {id:number}"
	start := strings.Index(src, "save")
	want := pkg.Location{Path: "use.ts", StartByte: start, EndByte: start + len("save")}
	if got, err := run(); err != nil || got[site].Member != want {
		t.Fatalf("complete ancestor: %v, %v, want %v", got, err, want)
	}
}

// +case=The same conditional needs a real element type before a literal
// can omit the optional receiver. Adding the declaration restores its target.
// +link=component://docs/compiler/analysis.md#缺失属性与类型拓宽
func TestTSCheckerOptionalRecovery(t *testing.T) {
	const src = `class Row {save(){}}
interface Page {row?: Row; entries: number[]}
function run(flag:boolean, page:Page) {
 const p=flag?page:{entries:[entry()]}
 p.row?.save()
}`
	start := strings.Index(src, "p.row")
	at := strings.LastIndex(src, "save")
	site := pkg.MemberSite{Path: "use.ts", Name: "save", ReceiverStartByte: start, ReceiverEndByte: start + len("p.row"), StartByte: at, EndByte: at + len("save")}
	sources := map[string]string{"use.ts": src}
	for _, complete := range []bool{false, true} {
		if complete {
			sources["entry.ts"] = "function entry():number {return 1}"
		}
		got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: sources}, []pkg.MemberSite{site}, nil)
		if err != nil || !complete && len(got) != 0 || complete && (got[site].Member.Path != "use.ts" || got[site].Member.StartByte != strings.Index(src, "save")) {
			t.Fatalf("complete=%t got=%v err=%v", complete, got, err)
		}
	}
}

// +case=Shared const aliases are traversed once. An exhausted budget
// must stop the proof before publishing the recovered member.
// +link=component://docs/compiler/analysis.md#缺失属性与类型拓宽
func TestTSCheckerOptionalAliasBudget(t *testing.T) {
	const src = `class Row {save(){}}
interface Page {row?: Row; entries: {items:number[]}}
function run(flag:boolean, page:Page) {
 const a=flag?page:{entries:{items:[]}}
 const b=flag?a:a, c=flag?b:b, d=flag?c:c, e=flag?d:d
 const f=flag?e:e, g=flag?f:f, h=flag?g:g, p=flag?h:h
 p.row?.save()
}`
	start := strings.Index(src, "p.row")
	at := strings.LastIndex(src, "save")
	site := pkg.MemberSite{Path: "use.ts", Name: "save", ReceiverStartByte: start, ReceiverEndByte: start + len("p.row"), StartByte: at, EndByte: at + len("save")}
	project := pkg.ReceiverProject{Sources: map[string]string{"use.ts": src}}
	exhausted := errors.New("exhausted")
	for _, limit := range []int{4, 64} {
		steps := 0
		batch := Batch{Queries: Queries{Charge: func(n int) error {
			steps += n
			if steps > limit {
				return exhausted
			}
			return nil
		}}}
		got, err := (Project{}).Receivers(t.Context(), project, []pkg.MemberSite{site}, &batch)
		if limit == 4 {
			if !errors.Is(err, exhausted) || len(got) != 0 || steps != limit+1 {
				t.Fatalf("steps=%d got=%v err=%v", steps, got, err)
			}
		} else if err != nil || got[site].Member.StartByte != strings.Index(src, "save") {
			t.Fatalf("steps=%d got=%v err=%v", steps, got, err)
		}
	}
}

// +case=Every reachable operand needs its own admitted declaration. A
// partial set, erased binding or conflicting import cannot preserve a subset.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestTSCheckerBatch(t *testing.T) {
	const use = "export function run(x:any){ x().save() }"
	const model = "export class A {save(){}} export class B {save(){}} export function make(){return new B()}"
	const store = "import {A,make} from './model';import type {make as erased} from './model'; const x=new A(); const y=make; const bad=erased"
	at := strings.Index(use, "x().save")
	site := pkg.MemberSite{Path: "app.ts", Name: "save", ReceiverStartByte: at, ReceiverEndByte: at + 3, StartByte: at + 4, EndByte: at + 8}
	input := func(text string, call bool) Projection {
		i := strings.LastIndex(store, text)
		return Projection{Operand: pkg.Location{Path: "store.ts", StartByte: i, EndByte: i + len(text)}, Call: call}
	}
	a, b := input("new A()", false), input("make", true)
	for _, tc := range []struct {
		name    string
		values  []Projection
		blocked bool
		limit   int
	}{
		{"both", []Projection{a, b}, false, 0},
		{"bad span", []Projection{a, input("mak", true)}, false, 0},
		{"erased", []Projection{a, input("erased", true)}, false, 0},
		{"conflict", []Projection{a, b}, true, 0},
		{"budget", []Projection{a, b}, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := pkg.ReceiverProject{Sources: map[string]string{"app.ts": use, "store.ts": store, "model.ts": model}}
			if tc.blocked {
				project.Imports = map[string]map[string]string{"store.ts": {"./model": ""}}
			}
			steps := 0
			exhausted := errors.New("exhausted")
			batch := Batch{Projections: map[pkg.MemberSite][]Projection{site: tc.values}, Queries: Queries{Charge: func(n int) error {
				steps += n
				if tc.limit != 0 && steps > tc.limit {
					return exhausted
				}
				return nil
			}}}
			got, err := (Project{}).Receivers(t.Context(), project, []pkg.MemberSite{site}, &batch)
			if (tc.limit != 0 && !errors.Is(err, exhausted)) || tc.limit == 0 && err != nil || len(got) > 0 {
				t.Fatalf("unexpected default result %v, %v", got, err)
			}
			proofs := batch.Evidence[site].Operands
			if tc.name != "both" {
				if len(proofs) != 0 {
					t.Fatalf("partial results %v", proofs)
				}
				return
			}
			if steps < 3 || len(proofs) != 2 || proofs[0].Member.Path != "model.ts" || proofs[0].Member.StartByte != strings.Index(model, "save") || proofs[1].Member.Path != "model.ts" || proofs[1].Member.StartByte != strings.LastIndex(model, "save") || proofs[1].Function.StartByte != strings.Index(model, "make") {
				t.Fatalf("%d steps, projections %+v", steps, proofs)
			}
		})
	}
}

// +case=The caller's dependency may use the same directory name as a
// generated summary. Its generic call signatures still belong to the caller.
// +link=component://docs/frontend/typescript.md#声明环境
func TestCallerDeclarationPath(t *testing.T) {
	const source = "import {make} from 'tools'; class Row {save(){}}; make<Row,number>().each(x=>x.save())"
	const decl = "export declare const make: {<T,U>():{each(cb:(arg:T)=>void): void}}"
	at := strings.LastIndex(source, "save")
	site := pkg.MemberSite{Path: "app.ts", Name: "save", StartByte: at, EndByte: at + 4, ReceiverStartByte: at - 2, ReceiverEndByte: at - 1}
	for _, path := range []string{"tools/index.d.ts", ".codegraph/0.d.ts"} {
		project := Project{Files: map[string]string{path: decl}, Paths: map[string][]string{"tools": {"/node_modules/" + path}}}
		got, err := project.Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": source}}, []pkg.MemberSite{site}, nil)
		if err != nil || got[site].Member.Path != "app.ts" || got[site].Member.StartByte != strings.Index(source, "save") {
			t.Errorf("%s: %v, %v", path, got, err)
		}
	}
}

// +case=An outer assignment need not preserve the captured value to
// preserve the declared field. Only reads can use this evidence.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestDeclaredCaptureEvidence(t *testing.T) {
	const src = `interface Entry { value: string }
function reader(input: Entry) {
  let current: Entry | undefined
  function read() {
    if (current) return current.value
  }
  current = input
  return read
}`
	at := strings.Index(src, "current.value")
	start := at + len("current.")
	site := pkg.MemberSite{Path: "app.ts", Name: "value", ReceiverStartByte: at, ReceiverEndByte: start - 1, StartByte: start, EndByte: start + len("value")}
	project := pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}
	for _, use := range []pkg.RelationKind{pkg.Reads, pkg.Writes, pkg.Calls} {
		b := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{site: use}}
		got, err := (Project{}).Receivers(t.Context(), project, []pkg.MemberSite{site}, &b)
		if err != nil {
			t.Fatal(err)
		}
		if use == pkg.Reads {
			if got[site].Member.StartByte != strings.Index(src, "value") {
				t.Errorf("missing declared field: %v", got)
			}
		} else if len(got) != 0 || len(b.Evidence) != 0 {
			t.Errorf("unexpected %s evidence: %v %v", use, got, b.Evidence)
		}
	}
}

// +case=The local assignment and tag select the correct reason even
// when both variants have one. Open or incomplete shapes stay unknown.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestNestedVariantRead(t *testing.T) {
	for _, tc := range []struct {
		name, other, beforeRead string
		want                    bool
	}{
		{"unique", `interface Other { kind: "ok" }`, "", true},
		{"duplicate", `interface Other { kind: "ok"; reason: string }`, "", true},
		{"intervening call", `interface Other { kind: "ok"; reason: string }`, "clear();", false},
		{"replacement", `interface Other { kind: "ok"; reason: string }`, "current = undefined;", false},
		{"index", `interface Other { kind: "ok"; [key: string]: string }`, "", false},
		{"incomplete", `interface Other extends Missing { kind: "ok" }`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.other + `
interface Failure { kind: "failed"; reason: string }
interface Response { outcome: Failure | Other }
function message(input: Response) {
  let current: Response | undefined
  let label: string
  function clear(){ current = undefined }
  current = input
  label = "result"
  if (current.outcome.kind === "failed") { ` + tc.beforeRead + ` return current.outcome.reason }
}`
			end := strings.LastIndex(src, ".reason")
			site := pkg.MemberSite{Path: "app.ts", Name: "reason", ReceiverStartByte: end - len("current.outcome"), ReceiverEndByte: end, StartByte: end + 1, EndByte: end + len(".reason")}
			b := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{site: pkg.Reads}}
			got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}, []pkg.MemberSite{site}, &b)
			proof, ok := got[site]
			if err != nil || ok != tc.want || len(b.Evidence) != 0 || ok && proof.Member.StartByte != strings.LastIndex(src, "reason:") {
				t.Fatalf("got %v alternatives %v err %v", got, b.Evidence, err)
			}
		})
	}
}

// +case=The optional guard in the skipped branch can only reach this
// read through the loop's next binding.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestIterationBinding(t *testing.T) {
	const src = `interface Entry { kind: "entry"; label: string }
interface Stop { kind: "stop"; done?: boolean }
function collect(rows: (Stop | Entry)[]) {
  for (const row of rows) {
    if (row.kind === "stop") {
      if (row.done) break
      continue
    }
    row.label
  }
}`
	at := strings.Index(src, "row.label")
	site := pkg.MemberSite{Path: "app.ts", Name: "label", ReceiverStartByte: at, ReceiverEndByte: at + 3, StartByte: at + 4, EndByte: at + 9}
	b := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{site: pkg.Reads}}
	got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}, []pkg.MemberSite{site}, &b)
	if err != nil || got[site].Member.StartByte != strings.Index(src, "label") {
		t.Fatalf("got %v, err %v", got, err)
	}
}

// +case=An imported value may be queried through an erased alias. A
// namespace path, a nullable intermediate or a conflicting import cannot
// supply the same evidence.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func TestQualifiedTypeQuery(t *testing.T) {
	const model = `interface Reader { open(): string }
export declare const lib: { reader: Reader; optional?: Reader }`
	for _, tc := range []struct {
		receiver, prefix string
		blocked, want    bool
	}{
		{"lib.reader", "typeof ", false, true},
		{"lib.reader", "", false, false},
		{"lib.optional", "typeof ", false, false},
		{"lib.reader", "typeof ", true, false},
	} {
		src := `import type {lib} from "./model"
type Query = ` + tc.prefix + tc.receiver + ".open"
		end := strings.Index(src, ".open")
		site := pkg.MemberSite{Path: "app.ts", Name: "open", ReceiverStartByte: end - len(tc.receiver), ReceiverEndByte: end, StartByte: end + 1, EndByte: end + 5}
		project := pkg.ReceiverProject{Sources: map[string]string{"app.ts": src, "model.ts": model}}
		if tc.blocked {
			project.Imports = map[string]map[string]string{"app.ts": {"./model": ""}}
		}
		got, err := (Project{}).Receivers(t.Context(), project, []pkg.MemberSite{site}, &Batch{})
		proof, ok := got[site]
		if err != nil || ok != tc.want || ok && (proof.Member.Path != "model.ts" || proof.Member.StartByte != strings.Index(model, "open")) {
			t.Errorf("%+v: got %v, err %v", tc, got, err)
		}
	}
}

// +case=Without a reaching value a declaration can support a read only.
// Keep the veto when the declared slot and narrowed receiver disagree.
// +link=component://docs/frontend/typescript.md#局部值的来源
func TestNestedFieldDeclaration(t *testing.T) {
	const head = `interface Row { label: string }
interface Empty { id: number }
`
	for _, tc := range []struct {
		slot, body string
		use        pkg.RelationKind
		want       bool
	}{
		{"row?: Row", "box.row?.label", pkg.Reads, true},
		{"row?: Row", "box.row.label", pkg.Reads, false},
		{"row: Row", "box.row.label", pkg.Writes, false},
		{"row: Row | Empty", "if ('label' in box.row) box.row.label", pkg.Reads, false},
		{"[name: string]: Row", "box.row.label", pkg.Reads, true},
	} {
		src := head + "function read(box: {" + tc.slot + "}) { " + tc.body + " }"
		start := strings.LastIndex(src, "box.row")
		at := strings.LastIndex(src, "label")
		site := pkg.MemberSite{Path: "app.ts", Name: "label", ReceiverStartByte: start, ReceiverEndByte: start + len("box.row"), StartByte: at, EndByte: at + 5}
		b := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{site: tc.use}, Projections: map[pkg.MemberSite][]Projection{site: nil}}
		got, err := (Project{}).Receivers(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}, []pkg.MemberSite{site}, &b)
		proofs := b.Evidence[site].PropertyOrigins
		_, veto := b.Projections[site]
		if err != nil || len(got) > 0 || !veto || len(b.Evidence[site].Operands) != 0 || len(proofs) != 0 && !tc.want ||
			tc.want && (len(proofs) != 1 || proofs[0].Member.StartByte != strings.Index(src, "label")) {
			t.Errorf("%+v: got %v, proofs %v, veto %t, err %v", tc, got, proofs, veto, err)
		}
	}
}
