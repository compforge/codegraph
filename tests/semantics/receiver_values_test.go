package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Only the imported slices.Clone preserves the element type. Keep the original selector role and the package variable's defining scope.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoCrossFileReceiverValues(t *testing.T) {
	const src = `package app
import copySlice "slices"
import other "example.org/other"
func Read(items []Item) {
 type Item struct { Unrelated int }
 _ = defaults.Label
 _ = active.Label
 _ = copySlice.Clone[Items](items)[0].Label
 out := copySlice.Clone(items)
 _ = out[0].Label
 out[0].Label = "new"
 _ = other.Clone(items)[0].Label
}
func Shadow(defaults any, copySlice any, items []Item) {
 _ = defaults.Label
 _ = copySlice.Clone(items)[0].Label
}`
	docs := []cg.Document{{Path: "app.go", Content: []byte(src)}, {Path: "model.go", Content: []byte(`package app
type Item struct { Label string }
type Items []Item
var defaults = &Item{}
var active *Item`)}}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "values", docs, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		want := map[int]cg.RelationKind{
			strings.Index(src, "active.Label") + len("active."):         cg.Reads,
			strings.Index(src, "(items)[0].Label") + len("(items)[0]."): cg.Reads,
			strings.Index(src, "defaults.Label") + len("defaults."):     cg.Reads,
			strings.Index(src, "out[0].Label") + len("out[0]."):         cg.Reads,
			strings.LastIndex(src, "out[0].Label") + len("out[0]."):     cg.Writes,
		}
		for _, r := range g.Relations() {
			if r.Location.Path != "app.go" || !r.Kind.IsUse() {
				continue
			}
			target, _ := g.Node(r.Target)
			if target.Name != "Label" {
				continue
			}
			if target.QualifiedName != "Item.Label" || target.Location.Path != "model.go" || r.Confidence != cg.Constrained || r.Kind != want[r.Location.StartByte] {
				t.Fatalf("%s unexpected %+v to %s", level, r, target.QualifiedName)
			}
			delete(want, r.Location.StartByte)
		}
		if len(want) != 0 {
			t.Errorf("%s missing selectors %v", level, want)
		}
	}
}

// +case=Returned closures can use typed parameters. A default value supplies an inferred parameter type only without an explicit annotation.
// +link=component://docs/frontend/javascript.md#模块绑定
func TestTypeScriptParameterReceivers(t *testing.T) {
	const lib = `export class Item { save() {} }
export interface Context { item: Item }
export function load(): Item | undefined {return undefined}`
	const src = `import {Context,load} from "./model"
function wrap(){return (ctx: Context) => ctx.item.save()}
function run(item=load()){
 const record = () => item?.save()
 return item ? item.save() : undefined
}
function explicit(item: any=load()){item.save()}
function shadow(load:any,item=load()){item.save()}`
	for _, ext := range []string{"ts", "tsx"} {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			path := "app." + ext
			g, _, err := cg.Analyze(t.Context(), "params", []cg.Document{{Path: path, Content: []byte(src)}, {Path: "model.ts", Content: []byte(lib)}}, cg.Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]bool{strings.Index(src, "ctx.item.save"): true, strings.Index(src, "item?.save"): true, strings.Index(src, "item.save() :"): true}
			for _, r := range g.Relations() {
				if r.Location.Path != path || r.Kind != cg.Calls {
					continue
				}
				target, _ := g.Node(r.Target)
				if target.Name != "save" {
					continue
				}
				if target.QualifiedName != "Item.save" || !want[r.Location.StartByte] || r.Confidence != cg.Constrained {
					t.Errorf("%s %s unexpected %+v", ext, level, r)
				}
				delete(want, r.Location.StartByte)
			}
			if len(want) != 0 {
				t.Errorf("%s %s missing calls %v", ext, level, want)
			}
		}
	}
}
