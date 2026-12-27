package pipeline

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=The member load is ordered independently from assignment to a
// destructured name. A branch preserves both the initial and stored value.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func TestMemberDispatchStages(t *testing.T) {
	const app = "app.tsx"
	const src = "import {load,save} from './operations';export function start(flag:boolean){const o={run:load};const pair={o};const before=o.run;if(flag)pair.o.run=save;const {run:after}=o;before();after()}"
	c := startProgram(t, map[string]string{app: src, "operations.ts": "export function load(){};export function save(){}"})
	span := func(text string) ir.Span {
		i := strings.Index(src, text)
		return ir.Span{Start: i, End: i + len(text)}
	}
	root, store := span("{run:load}"), span("pair.o.run")
	values := c.Scope.Files[app].Values
	if values.MemberRoots[store] != root || values.WriteSources[store].Start != strings.LastIndex(src, "save") {
		t.Fatalf("store %+v roots=%v writes=%v", store, values.MemberRoots, values.WriteSources)
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "reaching definitions":
			uses := c.Index.Reaching[app].Uses
			before, after := uses[span("o.run")], uses[span("run:after")]
			if before.MayBeUnbound || len(before.Sites) != 1 || before.Sites[0] != root || after.MayBeUnbound || len(after.Sites) != 2 || after.Sites[0] != root || after.Sites[1] != store {
				t.Fatalf("before=%+v after=%+v", before, after)
			}
		case "dispatch":
			for site, call := range c.CandidateCalls(c.Scope.Files[app]) {
				if len(site.Targets) == 0 || call.Name == "before" && len(site.Targets) != 1 || call.Name == "after" && len(site.Targets) != 2 {
					t.Fatalf("%s: %+v", call.Name, site)
				}
				for _, proof := range site.Targets {
					if proof.Basis != "callable_binding" || proof.Target.Path != "operations.ts" || proof.Location == nil || proof.Roles != ir.RoleCall {
						t.Fatal(proof)
					}
				}
			}
			return
		}
	}
	t.Fatal("missing dispatch")
}
