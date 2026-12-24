package tsprogram

import (
	"errors"
	"strings"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Class primitive contradictions and a second lexical binding
// never use a sibling guard. Independent reads in that file still bind.
// +link=component://docs/analysis.md#控制流与类型收窄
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

// +case=Every reachable operand needs its own admitted declaration. A
// partial set, erased binding or conflicting import cannot preserve a subset.
// +link=component://docs/compiler.md#编译器提供的接收者类型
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
			batch := Batch{Projections: map[pkg.MemberSite][]Projection{site: tc.values}, Charge: func(n int) error {
				steps += n
				if tc.limit != 0 && steps > tc.limit {
					return exhausted
				}
				return nil
			}}
			got, err := (Project{}).Receivers(t.Context(), project, []pkg.MemberSite{site}, &batch)
			if (tc.limit != 0 && !errors.Is(err, exhausted)) || tc.limit == 0 && err != nil || len(got) > 0 {
				t.Fatalf("unexpected default result %v, %v", got, err)
			}
			proofs := batch.Results[site]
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
// +link=component://docs/languages.md#声明环境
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
