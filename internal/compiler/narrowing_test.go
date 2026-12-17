package compiler

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/semantic"
)

// +case=The guard class, narrowed instance, selected method and call are separate semantic facts.
// +link=component://docs/compiler.md
func TestPythonNarrowingStages(t *testing.T) {
	const src = "from lib import Message as Event\ndef send(x): return x.encode() if isinstance(x, Event) else x\n"
	c := startProgram(t, map[string]string{"app.py": src, "lib.py": "class Message:\n    def encode(self):pass\n"})
	site := func(name string) semantic.SourceLocation {
		start := strings.LastIndex(src, name)
		return semantic.SourceLocation{Path: "app.py", Span: semantic.Span{Start: start, End: start + len(name)}}
	}
	guard, member := site("Event"), site("encode")
	start := strings.Index(src, "x.encode")
	receiver := semantic.Span{Start: start, End: start + 1}
	class := semantic.DeclarationRef("lib.py", 0)
	method := semantic.DeclarationRef("lib.py", 1)
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "control flow":
			flow := c.Flow["app.py"]
			if flow.Operands[guard.Span].Name != "Event" || len(c.Names) != 0 {
				t.Fatalf("flow: %+v", flow)
			}
		case "names":
			if targets := c.Names[guard].Targets; len(targets) != 1 || targets[0].Ref != class {
				t.Fatalf("test operand: %+v", targets)
			}
		case "guard operands":
			types := c.Values.Read(semantic.ExpressionKey{Path: guard.Path, Span: guard.Span})
			if len(types) != 1 || len(types[0].Layers) != 1 || types[0].Layers[0] != semantic.ClassValueLayer || len(c.Narrowed) != 0 {
				t.Fatalf("guard type: %+v", types)
			}
		case "type narrowing":
			typ := c.Narrowed["app.py"][receiver]
			if typ.Symbol.Anchor != class || len(typ.Layers) != 0 || len(c.Selections) != 0 {
				t.Fatalf("instance: %+v", typ)
			}
		case "inference":
			sel := c.Selections[member]
			if len(sel.Members) != 1 || sel.Members[0].Ref != method || len(c.Calls) != 0 {
				t.Fatalf("selector: %+v", sel)
			}
		case "references":
			if b := c.CalleeAt("app.py", member.Span); b == nil || len(b.Targets) != 1 || b.Targets[0].Ref != method {
				t.Fatalf("reference: %+v", b)
			}
		case "calls":
			for call, expr := range c.CandidateCalls(c.Scope.Files["app.py"]) {
				if expr.NameSpan == member.Span && len(call.Targets) == 1 && call.Targets[0].Target == method {
					return
				}
			}
		}
	}
	t.Fatal("missing narrowed call")
}
