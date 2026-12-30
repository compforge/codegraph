package pipeline

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

func declarationAt(t *testing.T, g *ir.Graph, path string, name ir.Span) ir.Ref {
	t.Helper()
	for i, d := range g.Scope.Files[path].Declarations {
		if d.NameSpan == name {
			return ir.DeclarationRef(path, i)
		}
	}
	t.Fatalf("missing declaration at %s %v", path, name)
	return ir.Ref{}
}

// +case=Only one proven reachable constructor supplies a result type.
// A local guard cannot narrow a shared result for the next caller.
// +link=component://docs/compiler/analysis.md#函数摘要
func TestReturnEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		proved     bool
	}{
		{"unreachable", "return new Row(); return missing()", true},
		{"separate classes", "if (flag) return new Row(); return new Draft()", false},
		{"missing path", "if (flag) return new Row(); return missing()", false},
		{"fallthrough", "if (flag) return new Row(); if (other) return new Draft()", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			factory := "export class Row { save(){} } class Draft { save(){} } export function read(){" + tc.body + "}"
			const caller = "import { read, Row } from './factory'; read().save(); const x=read(); if (x instanceof Row) x.save()"
			c := startProgram(t, map[string]string{"factory.ts": factory, "app.ts": caller})
			start := strings.Index(factory, "read()")
			key := ir.ResultKey("factory.ts", ir.Span{Start: start, End: start + 4})
			site := strings.Index(factory, "new Row()")
			want := ir.Span{Start: site, End: site + len("new Row()")}
			seen := 0
			for _, step := range c.passes() {
				if err := step.run(t.Context()); err != nil {
					t.Fatalf("%s: %v", step.name, err)
				}
				if step.name != "inference" && step.name != "reaching definitions" {
					continue
				}
				seen++
				value, ok := c.Values.Lookup(key)
				if ok != tc.proved {
					t.Fatalf("%s: result %+v", step.name, value)
				}
				if !ok {
					continue
				}
				exits := c.Index.Nodes[declarationAt(t, c.Graph, key.Path, key.Span)].Summary
				if exits.Coverage() != ir.CompleteReturns || len(exits.Returns) != 1 || exits.Returns[0] != want || len(value.Inputs) != 1 || value.Inputs[0].Path != key.Path || value.Inputs[0].Span != want || len(value.Types) != 1 || value.Types[0].Symbol.Anchor != ir.DeclarationRef(key.Path, 0) {
					t.Fatalf("%s: exits %+v, result %+v", step.name, exits, value)
				}
			}
			if seen != 2 {
				t.Fatal("missing inference or reaching definitions")
			}
		})
	}
}
