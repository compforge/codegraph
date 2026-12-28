package tsprogram

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=Only a fixed key survives an open type argument. A conflicting
// import also rules out the read, even if the SDK can locate its declaration.
func TestTSOpenProperty(t *testing.T) {
	const model = "export interface Box<T> { current:T; other:T }; export type Alias<T> = Box<T>"
	const src = `import {Alias} from "./model"
function run<T, K extends keyof Alias<T>>(box: Alias<T>, fixed: Pick<Alias<T>, "current">, pick: Pick<Alias<T>, K>) {
  box.current.save()
  fixed.current.save()
  pick.current.save()
}`
	p := pkg.ReceiverProject{Sources: map[string]string{"app.ts": src, "model.ts": model}}
	for _, blocked := range []bool{false, true} {
		if blocked {
			p.Imports = map[string]map[string]string{"app.ts": {"./model": ""}}
		}
		b := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{}}
		var sites []pkg.MemberSite
		for _, recv := range []string{"box", "fixed", "pick"} {
			start := strings.Index(src, recv+".current")
			key := start + len(recv) + 1
			s := pkg.MemberSite{Path: "app.ts", Name: "current", StartByte: key, EndByte: key + len("current"), ReceiverStartByte: start, ReceiverEndByte: key - 1}
			b.PropertyUses[s] = pkg.Reads
			sites = append(sites, s)
		}
		got, err := (Project{}).Receivers(t.Context(), p, sites, &b)
		if err != nil || len(b.Evidence) != 0 {
			t.Fatal(blocked, err, got, b.Evidence)
		}
		if blocked {
			if len(got) != 0 {
				t.Fatalf("conflicting import: %v", got)
			}
			continue
		}
		if len(got) != 2 {
			t.Fatalf("expected only the two fixed keys: %v", got)
		}
		for _, site := range sites[:2] {
			read := got[site].Member
			if read.Path != "model.ts" || read.StartByte != strings.Index(model, "current") {
				t.Errorf("wrong declaration for %v: %v", site, read)
			}
		}
	}
}

func TestTSPropertyConfidence(t *testing.T) {
	const model = "export interface Row { label:string }; export interface Child extends Row {}"
	const src = `import {Row, Child} from './model'
import {Row as ThroughConfig} from 'mapped'
declare function make():Row
declare function pick(n:1):Row
declare function pick(n:number):Row
function infer() { return make() }
type Local = Row
type Mapped = ThroughConfig
type Derived = ReturnType<typeof infer>
function update(target: Row) { target.label += "!" }
function read(plain:Local, remote:Mapped, derived:Derived, x:Row, y:Child, z:ThroughConfig, rows:Row[], maybe: Row | null, items?: readonly Row[]) {
 const copy=x
 return [plain.label, remote.label, derived.label, x.label, y.label, z.label, copy.label, make().label, pick(1).label, infer().label, rows.map(row=>row.label), items?.map(item=>item.label), maybe?.label]
}`
	project := pkg.ReceiverProject{Sources: map[string]string{"app.ts": src, "model.ts": model}, Workspace: map[string]string{"mapped": "model.ts"}}
	batch := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{}}
	var sites []pkg.MemberSite
	expected := map[pkg.MemberSite]bool{}
	for _, recv := range []string{"plain", "remote", "derived", "x", "y", "z", "copy", "make()", "pick(1)", "infer()", "row", "item", "maybe?", "target"} {
		start := strings.Index(src, recv+".label")
		at := start + len(recv) + 1
		site := pkg.MemberSite{Path: "app.ts", Name: "label", StartByte: at, EndByte: at + 5, ReceiverStartByte: start, ReceiverEndByte: start + len(strings.TrimSuffix(recv, "?"))}
		sites = append(sites, site)
		batch.PropertyUses[site] = pkg.Reads
		if recv == "target" {
			batch.PropertyUses[site] = ir.ReadWriteUse
		}
		expected[site] = recv == "plain" || recv == "x" || recv == "copy" || recv == "make()"
	}
	proofs, err := (Project{}).Receivers(t.Context(), project, sites, &batch)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sites {
		if proofs[s].Member.Path != "model.ts" || (batch.Properties[s] == DirectProperty) != expected[s] {
			t.Errorf("%s: proof %+v, confidence %v", src[s.ReceiverStartByte:s.StartByte], proofs[s], batch.Properties[s])
		}
	}
}

// +case=The same mapped field has one source location or an external
// origin depending on the admitted project. An open key proves neither.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func TestMappedOptionalRead(t *testing.T) {
	const model = "export interface Options { label: string; size: number }"
	const src = `import type { Options } from "options"
function run<K extends keyof Options>(patch: Partial<Options>, open: Pick<Partial<Options>, K>) {
  return [patch.label, open.label]
}`
	var sites []pkg.MemberSite
	for _, recv := range []string{"patch", "open"} {
		start := strings.Index(src, recv+".label")
		key := start + len(recv) + 1
		sites = append(sites, pkg.MemberSite{Path: "main.ts", Name: "label", StartByte: key, EndByte: key + 5, ReceiverStartByte: start, ReceiverEndByte: key - 1})
	}
	for _, external := range []bool{false, true} {
		var sdk Project
		p := pkg.ReceiverProject{Sources: map[string]string{"main.ts": src}}
		if external {
			sdk.Files = map[string]string{"options/index.d.ts": model}
		} else {
			p.Sources["model.ts"] = model
			p.Workspace = map[string]string{"options": "model.ts"}
		}
		batch := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{sites[0]: pkg.Reads, sites[1]: pkg.Reads}}
		got, err := sdk.Receivers(t.Context(), p, sites, &batch)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := got[sites[1]]; ok || len(batch.Evidence[sites[1]].PropertyOrigins) != 0 {
			t.Fatalf("open key: %v %v", got, batch.Evidence)
		}
		if external {
			if got[sites[0]] != (pkg.ReceiverType{MemberOrigin: pkg.OriginExternal}) || len(batch.Evidence[sites[0]].PropertyOrigins) != 0 {
				t.Fatalf("external: %v %v", got, batch.Evidence)
			}
		} else if read := batch.Evidence[sites[0]].PropertyOrigins; len(read) != 1 || read[0].Member.Path != "model.ts" || read[0].Member.StartByte != strings.Index(model, "label") || len(got) != 0 {
			t.Fatalf("local: %v %v", got, read)
		}
	}
}

// +case=Missing library types leave the field declaration intact. Supplying
// the type can disprove the write. Neither result supplies a runtime target.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func TestOptionalFieldWriteEvidence(t *testing.T) {
	const src = `import type { Limit } from "limits"
interface Settings { count?: number }
function update(row: Settings, value: Limit) { row.count = value }`
	start := strings.Index(src, "row.count")
	key := start + len("row.")
	site := pkg.MemberSite{Path: "main.ts", Name: "count", StartByte: key, EndByte: key + len("count"), ReceiverStartByte: start, ReceiverEndByte: key - 1}
	project := pkg.ReceiverProject{Sources: map[string]string{"main.ts": src}}
	for _, tc := range []struct {
		name, declaration string
		want              bool
	}{
		{"unavailable", "", true},
		{"compatible", "export type Limit = number", true},
		{"incompatible", "export type Limit = string", false},
		{"dynamic", "export type Limit = any", false},
		{"unknown", "export type Limit = unknown", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sdk Project
			if tc.declaration != "" {
				sdk.Files = map[string]string{"limits/index.d.ts": tc.declaration}
			}
			batch := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{site: pkg.Writes}}
			got, err := sdk.Receivers(t.Context(), project, []pkg.MemberSite{site}, &batch)
			if err != nil {
				t.Fatal(err)
			}
			writes := batch.Evidence[site].PropertyOrigins
			if len(got) != 0 || len(writes) != 0 && !tc.want {
				t.Fatalf("receivers %v, writes %v", got, writes)
			}
			if tc.want && (len(writes) != 1 || writes[0].Member.Path != site.Path || writes[0].Member.StartByte != strings.Index(src, "count")) {
				t.Fatalf("expected Settings.count, got %v", writes)
			}
		})
	}
}

// +case=The checker can flatten union properties to local roots even if
// one branch has no direct declaration. Never publish a partial set.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func TestOptionalUnionFieldEvidence(t *testing.T) {
	const src = `import type { Other } from "library"
interface Item { label: string }
interface Draft { label?: string }
function read(pair: Item | Draft, mixed: Item | Draft | Other,
  mapped: Item | Partial<Draft>, callback: Item | { label?: () => void },
  missing: Item | Draft | { [key: string]: string }) {
  return [pair.label, mixed.label, mapped.label, callback.label, missing.label]
}`
	sdk := Project{Files: map[string]string{"library/index.d.ts": "export interface Other { label?: string }"}}
	project := pkg.ReceiverProject{Sources: map[string]string{"main.ts": src}}
	batch := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{}}
	var sites []pkg.MemberSite
	for _, recv := range []string{"pair", "mixed", "mapped", "callback", "missing"} {
		start := strings.Index(src, recv+".label")
		key := start + len(recv) + 1
		site := pkg.MemberSite{Path: "main.ts", Name: "label", StartByte: key, EndByte: key + 5, ReceiverStartByte: start, ReceiverEndByte: key - 1}
		sites = append(sites, site)
		batch.PropertyUses[site] = pkg.Reads
	}
	got, err := sdk.Receivers(t.Context(), project, sites, &batch)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 || len(batch.Evidence) != 1 || len(batch.Evidence[sites[0]].PropertyOrigins) != 2 {
		t.Fatalf("receivers %v, property origins %v", got, batch.Evidence)
	}
}

// +case=The same spelling can name a public key and two unrelated private
// fields. Only a receiver with the lexical class's private field qualifies.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func TestOptionalPrivateField(t *testing.T) {
	const src = `class First { #tag?: string }
class Second {
  #tag?: string
  "#tag"?: number
  read(other: First) { return [this.#tag, other.#tag, this["#tag"]] }
  write() { this.#tag = "ok" }
}`
	batch := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{}}
	var sites []pkg.MemberSite
	site := func(expr, key string, use pkg.RelationKind) pkg.MemberSite {
		start := strings.Index(src, expr)
		at := start + strings.Index(expr, key)
		s := pkg.MemberSite{Path: "main.ts", Name: "#tag", StartByte: at, EndByte: at + len(key), ReceiverStartByte: start, ReceiverEndByte: at - 1}
		sites = append(sites, s)
		batch.PropertyUses[s] = use
		return s
	}
	private := strings.LastIndex(src, "#tag?:")
	want := map[pkg.MemberSite]int{
		site("this.#tag", "#tag", pkg.Reads):      private,
		site("this.#tag =", "#tag", pkg.Writes):   private,
		site(`this["#tag"]`, `"#tag"`, pkg.Reads): strings.Index(src, `"#tag"?:`),
	}
	site("other.#tag", "#tag", pkg.Reads)
	project := pkg.ReceiverProject{Sources: map[string]string{"main.ts": src}}
	got, err := (Project{}).Receivers(t.Context(), project, sites, &batch)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 || len(batch.Evidence) != len(want) {
		t.Fatalf("receivers %v, property origins %v", got, batch.Evidence)
	}
	for s, at := range want {
		if proofs := batch.Evidence[s].PropertyOrigins; len(proofs) != 1 || proofs[0].Member.StartByte != at {
			t.Fatalf("site %v got %v, want field at %d", s, proofs, at)
		}
	}
}
