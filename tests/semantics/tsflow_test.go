package semantics_test

import (
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Both concrete callbacks have their own invocation evidence.
// An unproven callback on a reachable path invalidates the entire join.
func TestTSFlowAcrossDocuments(t *testing.T) {
	for _, ext := range []string{"ts", "tsx", "js"} {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			for _, update := range []string{"b", "missing"} {
				src := "import {a,b} from '../lib/jobs'; export function run(flag){let f=a; for(;flag;f=" + update + "){f(); continue}}"
				g, _, err := cg.Analyze(t.Context(), "loop", []cg.Document{
					{Path: "app/run." + ext, Content: []byte(src)},
					{Path: "lib/jobs.js", Content: []byte("export function a(){} export function b(){}")},
				}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
				if err != nil {
					t.Fatal(err)
				}
				var got, want []string
				if update == "b" {
					want = []string{"a", "b"}
				}
				for _, edge := range g.Relations() {
					if edge.Kind != cg.Calls {
						continue
					}
					target, _ := g.Node(edge.Target)
					if target.Location.Path != "lib/jobs.js" || edge.Confidence != cg.Constrained {
						t.Fatalf("unexpected call %+v", edge)
					}
					checkDependencyEvidence(t, g, edge.ID)
					got = append(got, target.Name)
				}
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Fatalf("%s/%s update=%s got %v, want %v", ext, level, update, got, want)
				}
			}
		}
	}
}

// +case=A replacement on one possible receiver invalidates the whole
// static call. Two subclasses may share a method but have distinct stores.
func TestTSFlowPrototypeAlternatives(t *testing.T) {
	for _, classes := range []string{
		"export class A {save(){}} export class B {save(){}}",
		"class Base {save(){}} export class A extends Base {} export class B extends Base {}",
	} {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			for _, write := range []string{"", "B.prototype.save=other;"} {
				src := "import {B,a,b,other} from '../lib/jobs';export function run(flag:boolean){const x={row:a()};if(flag)x.row=b();" + write + "x.row.save()}"
				g, _, err := cg.Analyze(t.Context(), "prototype", []cg.Document{
					{Path: "app/run.ts", Content: []byte(src)},
					{Path: "lib/jobs.ts", Content: []byte(classes + " export function a(){return new A()} export function b(){return new B()} export function other(){}")},
				}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
				if err != nil {
					t.Fatal(err)
				}
				var calls int
				for _, e := range g.Relations() {
					if e.Kind != cg.Calls || e.Location.Path != "app/run.ts" {
						continue
					}
					if src[e.Location.StartByte:e.Location.EndByte] == "x.row.save()" {
						calls++
						checkDependencyEvidence(t, g, e.ID)
					}
				}
				if write != "" && calls != 0 || write == "" && calls == 0 {
					t.Fatalf("%s %s write=%q calls=%d", level, classes, write, calls)
				}
			}
		}
	}
}

// +case=An implicit exception may enter cleanup before the first write.
// Only the post-cleanup observation excludes the escaping exception.
func TestTSFlowCleanupSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"normal", "try{slot.cb=a;switch(key){case 0:slot.cb=b;case 1:break}}finally{copy={...slot};slot.cb=u}copy.cb()", []string{"a", "b"}},
		{"inside", "try{slot.cb=a}finally{copy={...slot};copy.cb()}", nil},
		{"throw", "try{slot.cb=a;throw u}finally{copy={...slot}}copy.cb()", nil},
		{"outer catch", "try{try{slot.cb=a}finally{copy={...slot}}}catch{}copy.cb()", nil},
		{"break", "while(key){try{slot.cb=a;break}finally{copy={...slot}}}copy.cb()", nil},
		{"continue", "while(key){try{slot.cb=a;continue}finally{copy={...slot}}}copy.cb()", nil},
		{"restore", "slot[key]=u;slot.cb=b;slot.cb()", []string{"b"}},
		{"later", "slot[key]=u;slot.cb=b;slot[key]=u;slot.cb()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, ext := range []string{"ts", "tsx", "js"} {
				for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
					src := "import {a} from '../lib/a.js';import {b} from '../lib/b';export function run(key,u){let slot={cb:u};let copy;" + tc.body + "}"
					g, _, err := cg.Analyze(t.Context(), "cleanup", []cg.Document{
						{Path: "app/main." + ext, Content: []byte(src)},
						{Path: "lib/a.js", Content: []byte("export function a(){}")},
						{Path: "lib/b.ts", Content: []byte("export function b(){}")},
					}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for _, e := range g.Relations() {
						if e.Kind != cg.Calls {
							continue
						}
						n, _ := g.Node(e.Target)
						if e.Confidence != cg.Constrained || len(e.Evidence) != 1 || e.Evidence[0].Location == nil {
							t.Fatal(e)
						}
						at := e.Evidence[0].Location
						if src[at.StartByte:at.EndByte] != n.Name {
							t.Fatalf("source %v, target %s", at, n.Name)
						}
						got = append(got, n.Name)
						checkDependencyEvidence(t, g, e.ID)
					}
					slices.Sort(got)
					if !slices.Equal(got, tc.want) {
						t.Fatalf("%s/%s got %v want %v", ext, level, got, tc.want)
					}
				}
			}
		})
	}
}

// +case=The same name remains speculative for a bare parameter but
// cannot identify a method of a dynamic constructor or one of its fields.
func TestTSFlowConstructorFallback(t *testing.T) {
	const source = "class Unrelated {save(){}} function run(C:any,p){ const x=new C(); const {part}=new C(); x.save();part.save();p.save() }"
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "fallback", []cg.Document{{Path: "app.ts", Content: []byte(source)}}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Calls {
				continue
			}
			got, _ := g.Node(edge.Target)
			if got.QualifiedName != "Unrelated.save" || source[edge.Location.StartByte:edge.Location.EndByte] != "p.save()" || edge.Confidence != cg.Speculative {
				t.Fatalf("%s unexpected %v", level, edge)
			}
			calls++
		}
		if calls != 1 {
			t.Fatalf("%s got %d calls", level, calls)
		}
	}
}

// +case=Constructor identity comes from reaching assignments, including
// both operands of an immutable choice. A stale annotation cannot prove
// a method after an arbitrary input reaches the read.
func TestTSFlowInstanceStores(t *testing.T) {
	for _, arg := range []string{"", "0"} {
		param := ""
		if arg != "" {
			param = "v:number"
		}
		model := "export class A {save(" + param + "){}} export class B {save(" + param + "){}} export class C {save(v:string){}}"
		const head = "import {A,B,C} from '../model/items';export function run(flag:boolean,input:any){"
		for _, tc := range []struct {
			name, body string
			want       []string
		}{
			{"unknown", "let x:A=new A();if(flag)x=input;", nil},
			{"overwrite", "let x:A|B=new A();x=input;x=new B();", []string{"B.save"}},
			{"direct", "let x:A|B=new A();x=new B();", []string{"B.save"}},
			{"conditional", "const x=flag?new A():new B();", []string{"A.save", "B.save"}},
			{"wrong argument", "const x=flag?new A():new C();", nil},
		} {
			t.Run(tc.name+"("+arg+")", func(t *testing.T) { checkModelCalls(t, model, "", head+tc.body+"x.save("+arg+")}", tc.want) })
		}
	}
}

// +case=Runtime constructions identify both implementations. A type
// alone, a missing branch or an overwritten method supplies no proof.
func TestTSFlowInstances(t *testing.T) {
	const model = "export class A {save(){} onlyA(){}} export class B {save(){}}"
	const head = "import {A,B} from '../model/items';export function run(flag:boolean,v:A|B){"
	const setup = "let x:A|B=new A();if(flag)x=new B();"
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"two", setup + "x.save()", []string{"A.save", "B.save"}},
		{"type only", "v.save()", nil},
		{"one sided", setup + "x.onlyA()", nil},
		{"guard", setup + "if(x instanceof A)x.onlyA()", []string{"A.onlyA"}},
		{"unknown", "let x:A|B=new A();if(flag)x=missing;x.save()", nil},
		{"prototype", setup + "B.prototype.save=missing;x.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, "", head+tc.body+"}", tc.want) })
	}
}

// +case=Only the final writes to a returned field supply its receiver.
// Missing branches, conflicting constructions and later writes prevent
// dispatch even when another branch contains a recognizable method.
func TestTSFlowReturnedField(t *testing.T) {
	const model = "class A {save(){}} class B {save(){}} export function make(flag:boolean){const a=new A(),b=new B(),c=new A();"
	const use = "import {make} from '../model/items'; export function run(){make(true).item.save()}"
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"last", "return {...missing,item:b,...{item:a,unused:discarded}}", []string{"A.save"}},
		{"alternatives", "return {...missing,item:a,...(flag?{item:c}:{})}", []string{"A.save"}},
		{"late unknown", "return {item:a,...missing}", nil},
		{"partial", "return {...missing,...(flag?{item:a}:{})}", nil},
		{"conflict", "return {...missing,item:a,...(flag?{item:b}:{})}", nil},
		{"replacement", "a.save=missing;return {...missing,item:a}", nil},
		{"captured", "function change(){a.save=missing} change();return {...missing,item:a}", nil},
		{"multiple exits", "if(flag)return {...missing,item:b};return {...missing,item:a}", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model+tc.body+"}", "", use, tc.want) })
	}
	t.Run("wrong argument", func(t *testing.T) {
		checkModelCalls(t, model+"return {...missing,item:a}}", "", "import {make} from '../model/items';make('bad').item.save()", nil)
	})
}

// +case=Each map supplies its own result and must accept the actual key.
// An unrelated class with a get method keeps its original result.
func TestTSFlowMapResults(t *testing.T) {
	const model = "export class A {save(){} onlyA(){}} export class B {save(){}} export class Custom {get(k:string):A|undefined{throw 0}}"
	const head = "import {A,B,Custom} from '../model/items'; export function read(flag:boolean,a:ReadonlyMap<string,A>,b:Map<string,B>,n:Map<number,B>,x:Custom,y:Custom){"
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"both", "const m=flag?a:b;m.get('id')?.save()", []string{"A.save", "B.save"}},
		{"partial", "const m=flag?a:b;m.get('id')?.onlyA()", nil},
		{"wrong key", "const m=flag?a:n;m.get('id')?.save()", nil},
		{"custom", "const m=flag?x:y;m.get('id')?.save()", []string{"A.save"}},
		{"mixed", "const m=flag?a:x;m.get('id')?.save()", nil},
		{"unrelated write", "function elsewhere(){const x={n:1}; x.n=2} const m=flag?a:b;m.get('id')?.save()", []string{"A.save", "B.save"}},
		{"computed write", "const m=flag?a:b;m[missing]=missing;m.get('id')?.save()", nil},
		{"replacement", "const m=flag?a:b;m.get=missing;m.get('id')?.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, "", head+tc.body+"}", tc.want) })
	}
}

// +case=An empty insertion preserves the earlier input. An aliased
// mutation with an unknown result invalidates subsequent reads.
func TestTSFlowArrayWrites(t *testing.T) {
	const model = "export class A {save(){}};export class B {save(){}}"
	const src = "import {A,B} from '../model/items';export function run(i:number){const q=[];const alias=q;q.push(new A());alias.unshift(...[]);q[i].save();alias.fill(new B());q[i].save()}"
	checkModelCalls(t, model, "", src, []string{"A.save"})
}

// +case=Two different properties copied at one spread keep independent
// source operands even inside a finally block.
func TestTSFlowSpreadSlots(t *testing.T) {
	const src = `import {A,B} from '../lib/jobs'
export function run(){
 const x={}
 x.a=new A()
 x.b=new B()
 try {} finally {
    const y={...x}
    x.a=new B()
    y.a.save()
    y.b.send()
 }
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "spread", []cg.Document{
			{Path: "app/run.ts", Content: []byte(src)},
			{Path: "lib/jobs.ts", Content: []byte("export class A {save(){}} export class B {send(){}}")},
		}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Calls {
				continue
			}
			n, _ := g.Node(edge.Target)
			if n.Kind == cg.Method {
				got = append(got, n.QualifiedName)
				checkDependencyEvidence(t, g, edge.ID)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, []string{"A.save", "B.send"}) {
			t.Fatalf("%s copied calls %v", level, got)
		}
	}
}
