package semantics_test

import "testing"

// +case=The SDK must prove the same source member for every possible
// value. A fallback may be empty, but two classes can be structurally
// compatible while declaring different methods.
// +link=component://docs/compiler/analysis.md#索引签名
func TestTSEnumerationCoverage(t *testing.T) {
	const model = "export class Row { save(){} }\nexport class Other { save(){} }"
	const head = `import {Row, Other} from "../model/items"
 export function run(rows:Record<string,Row>, row:Row, other:Other, unknown:any) {
 `
	hit := []string{"Row.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"same declaration", "Object.values({...rows,row}).map(x=>x.save())", hit},
		{"same fallback", "Object.entries(rows??{row}).map(([,x])=>x.save())", hit},
		{"source aliases", "const a={...rows,other}; const b=a; Object.values(b).map(x=>x.save())", nil},
		{"entry loop", "for(const [,x] of Object.entries({...rows, other})) x.save()", nil},
		{"copied result", "const values=Object.values({...rows, other}); values.map(x=>x.save())", nil},
		{"element read", "Object.values({...rows, other})[0].save()", nil},
		{"unknown spread", "const a={...rows,...unknown}; Object.values(a).map(x=>x.save())", nil},
		{"find", "Object.values({...rows, other}).find(()=>true)?.save()", nil},
		{"independent key", "for(const [k,x] of Object.entries({...rows, other})){ rows[k].save(); x.save() }", hit},
		{"last explicit property", "Object.values({...{item:other},item:row})[0].save()", hit},
		{"mapper result", "Object.values({...rows, other}).map(()=>row)[0].save()", hit},
		{"independent body", "Object.values({...rows, other}).map(x=>{row.save();x.save()})", hit},
		{"custom values", "const Object={values(_:unknown){return [row]}}; Object.values({...rows,other}).map(x=>x.save())", hit},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, "export {}", head+tc.body+"\n}", tc.want) })
	}
}
