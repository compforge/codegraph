package tsprogram

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Only a fixed key survives an open type argument. A conflicting
// import also rules out the read, even if the SDK can locate its declaration.
func TestTSOpenProperty(t *testing.T) {
	const model = "export interface Box<T> { current:T; other:T }; export type Alias<T> = Box<T>"
	const src = `import {Alias} from "./model"
function run<T, K extends keyof Alias<T>>(box: Alias<T>, pick: Pick<Alias<T>, K>) {
  box.current.save()
  pick.current.save()
}`
	p := pkg.ReceiverProject{Sources: map[string]string{"app.ts": src, "model.ts": model}}
	for _, blocked := range []bool{false, true} {
		if blocked {
			p.Imports = map[string]map[string]string{"app.ts": {"./model": ""}}
		}
		b := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{}}
		var sites []pkg.MemberSite
		for _, recv := range []string{"box", "pick"} {
			start := strings.Index(src, recv+".current")
			key := start + len(recv) + 1
			s := pkg.MemberSite{Path: "app.ts", Name: "current", StartByte: key, EndByte: key + len("current"), ReceiverStartByte: start, ReceiverEndByte: key - 1}
			b.PropertyUses[s] = pkg.Reads
			sites = append(sites, s)
		}
		got, err := (Project{}).Receivers(t.Context(), p, sites, &b)
		if err != nil || len(got) != 0 || len(b.Results[sites[1]]) != 0 {
			t.Fatal(blocked, err, got, b.Results)
		}
		read := b.Results[sites[0]]
		if blocked && len(read) != 0 || !blocked && (len(read) != 1 || read[0].Member.Path != "model.ts" || read[0].Member.StartByte != strings.Index(model, "current")) {
			t.Fatal(blocked, read)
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
function read(plain:Local, remote:Mapped, derived:Derived, x:Row, y:Child, z:ThroughConfig, rows:Row[], maybe: Row | null) {
 const copy=x
 return [plain.label, remote.label, derived.label, x.label, y.label, z.label, copy.label, make().label, pick(1).label, infer().label, rows.map(row=>row.label), maybe?.label]
}`
	project := pkg.ReceiverProject{Sources: map[string]string{"app.ts": src, "model.ts": model}, Workspace: map[string]string{"mapped": "model.ts"}}
	batch := Batch{PropertyUses: map[pkg.MemberSite]pkg.RelationKind{}}
	var sites []pkg.MemberSite
	expected := map[pkg.MemberSite]bool{}
	for _, recv := range []string{"plain", "remote", "derived", "x", "y", "z", "copy", "make()", "pick(1)", "infer()", "row", "maybe?"} {
		start := strings.Index(src, recv+".label")
		at := start + len(recv) + 1
		site := pkg.MemberSite{Path: "app.ts", Name: "label", StartByte: at, EndByte: at + 5, ReceiverStartByte: start, ReceiverEndByte: start + len(strings.TrimSuffix(recv, "?"))}
		sites = append(sites, site)
		batch.PropertyUses[site] = pkg.Reads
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
