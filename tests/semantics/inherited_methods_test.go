package semantics_test

import (
	"context"
	"errors"
	"testing"

	"github.com/compforge/codegraph"
)

func TestInheritedMethodImportedBaseIncremental(t *testing.T) {
	ctx := context.Background()
	g, _, err := buildTestBuilder(ctx, "batch", []codegraph.Document{{Path: "main.ts", Content: []byte("import {Base} from './barrel';class Child extends Base {entry(){this.run()}}")}}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = g.AddDocuments(ctx, codegraph.Document{Path: "barrel.ts", Content: []byte("export {Base} from './base'")}, codegraph.Document{Path: "base.ts", Content: []byte("export class Base {run(){}}")}); err != nil {
		t.Fatal(err)
	}
	report, err := g.Wait(ctx)
	if err != nil || hasDiagnostic(report, "dynamic_call") || hasDiagnostic(report, "unresolved_type_relation") {
		t.Fatal(report, err)
	}
	count := 0
	for _, r := range g.Result().Relations() {
		if r.Kind == codegraph.Calls {
			n, _ := g.Result().Node(r.Target)
			if n.Kind == codegraph.Method {
				count++
				if n.Location.Path != "base.ts" || r.Evidence[0].Basis != "inherited_method" || r.Location.Path != "main.ts" {
					t.Fatal(r, n)
				}
			}
		}
	}
	if count != 1 {
		t.Fatal(g.Result().Relations())
	}
}

func TestInheritedMethodBudgetRollback(t *testing.T) {
	ctx := context.Background()
	g, _, err := buildTestBuilder(ctx, "budget", []codegraph.Document{{Path: "base.js", Content: []byte("export class Base {run(){}}")}}, codegraph.Options{Resources: codegraph.ResourcePolicy{MaxRelations: 12}})
	if err != nil {
		t.Fatal(err)
	}
	before := len(g.Result().Nodes())
	if err = g.AddDocuments(ctx, codegraph.Document{Path: "child.js", Content: []byte("import {Base} from './base';class Child extends Base {entry(){this.run()}}")}); err != nil {
		t.Fatal(err)
	}
	if _, err = g.Wait(ctx); !errors.Is(err, codegraph.ErrBuildBudget) {
		t.Fatal(err)
	}
	if len(g.Result().Nodes()) != before {
		t.Fatal("failed batch published")
	}
}
