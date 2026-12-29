package tsprogram

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=Even the last budget charge or cancellation must preserve the
// previous successful batch, including property evidence and omitted sites.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func TestExpressionBatchPublication(t *testing.T) {
	const src = `class Row {save(){}}
function run(first:Row, second:Row, x:Row|number){
 first.save()
 second.save()
 first.absent
 if(typeof x==="number")return
 return [()=>x.save(),()=>{x=1}]
}`
	site := func(receiver, name string) pkg.MemberSite {
		start := strings.Index(src, receiver+"."+name)
		key := start + len(receiver) + 1
		return pkg.MemberSite{Path: "app.ts", Name: name, StartByte: key, EndByte: key + len(name), ReceiverStartByte: start, ReceiverEndByte: key - 1}
	}
	sites := []pkg.MemberSite{site("first", "save"), site("second", "save"), site("first", "absent"), site("x", "save")}
	project := pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}
	batch := Batch{Expressions: map[pkg.Location]Expression{}}
	total := 0
	batch.Queries.Charge = func(n int) error { total += n; return nil }
	run := func(ctx context.Context) (map[pkg.MemberSite]pkg.ReceiverType, error) {
		return (Project{}).Receivers(ctx, project, sites, &batch)
	}
	got, err := run(t.Context())
	if err != nil || len(got) != 2 || len(batch.Expressions) != 2 || len(batch.Missing) != 1 || got[sites[3]].Member.Path != "" || total <= 1 {
		t.Fatalf("%v: %v %+v", err, got, batch)
	}
	old := pkg.MemberSite{Name: "previous"}
	batch.Missing = map[pkg.MemberSite]MissingMember{old: {}}
	batch.Properties = map[pkg.MemberSite]PropertyProof{old: IndexRead}
	for _, cancelled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		exhausted := errors.New("last charge")
		want := exhausted
		if cancelled {
			want = context.Canceled
		}
		left := total
		batch.Queries.Charge = func(n int) error {
			left -= n
			if left > 0 {
				return nil
			}
			if cancelled {
				cancel()
				return nil
			}
			return exhausted
		}
		got, err = run(ctx)
		cancel()
		_, previous := batch.Missing[old]
		if got != nil || !errors.Is(err, want) || !previous || len(batch.Missing) != 1 || len(batch.Properties) != 1 || batch.Properties[old] != IndexRead || len(batch.Expressions) != 2 {
			t.Fatalf("cancel=%v result=%v err=%v batch=%+v", cancelled, got, err, batch)
		}
	}
	batch.Queries.Charge = nil
	if _, err = run(t.Context()); err != nil || len(batch.Missing) != 1 || len(batch.Properties) != 0 {
		t.Fatal(batch, err)
	}
}

// +case=Receiver narrowing belongs to the load. Neither an unrelated
// declaration nor a conflicting import can supply the type of the load.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestExpressionProjection(t *testing.T) {
	const src = "import {Item} from './model'; function run(x:unknown){ if(x instanceof Item) x.save() }"
	const model = "export class Item { save(){} }"
	start := strings.LastIndex(src, "x.save")
	site := pkg.MemberSite{Path: "use.ts", Name: "save", ReceiverStartByte: start, ReceiverEndByte: start + 1, StartByte: start + 2, EndByte: start + 6}
	at := pkg.Location{Path: site.Path, StartByte: start, EndByte: start + 1}
	project := pkg.ReceiverProject{Sources: map[string]string{site.Path: src, "model.ts": model}}
	run := func(b *Batch) (map[pkg.MemberSite]pkg.ReceiverType, error) {
		return (Project{}).Receivers(t.Context(), project, []pkg.MemberSite{site}, b)
	}
	plain, err := run(nil)
	if err != nil || plain[site].Member.Path != "model.ts" {
		t.Fatal(plain, err)
	}
	steps := 0
	batch := Batch{Expressions: map[pkg.Location]Expression{}, Queries: Queries{Charge: func(n int) error { steps += n; return nil }}}
	got, err := run(&batch)
	if err != nil || got[site] != plain[site] || steps == 0 {
		t.Fatal(got, steps, err)
	}
	batch.Queries.Release()
	batch.Queries.Release()
	if batch.Queries.Charge != nil {
		t.Fatal("retained SDK charge callback")
	}
	e := batch.Expressions[at]
	if len(batch.Expressions) != 1 || e.Value.Declaration.Path != "model.ts" || e.Value.Declaration.StartByte != strings.Index(model, "Item") || len(e.Inputs) != 1 ||
		e.Inputs[0].Key.Role != ir.DeclarationType || e.Inputs[0].Key.Start != strings.Index(src, "x:unknown") || e.Inputs[0].Declaration.Path != "" {
		t.Fatalf("projected declaration and use: %+v", e)
	}
	exhausted := errors.New("expression budget")
	limited := Batch{Expressions: map[pkg.Location]Expression{}, Queries: Queries{Charge: func(n int) error {
		steps -= n
		if steps <= 0 {
			return exhausted
		}
		return nil
	}}}
	if got, err := run(&limited); !errors.Is(err, exhausted) || got != nil || len(limited.Expressions) != 0 {
		t.Fatal(got, err, limited.Expressions)
	}
	project.Imports = map[string]map[string]string{site.Path: {"./model": ""}}
	blocked := Batch{Expressions: map[pkg.Location]Expression{}}
	if got, err := run(&blocked); err != nil || len(got) != 0 || len(blocked.Expressions) != 0 {
		t.Fatal(got, err, blocked.Expressions)
	}
}
