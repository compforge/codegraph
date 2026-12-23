package main

import (
	"fmt"
	"strings"

	cg "github.com/compforge/codegraph"
)

// Every fixture has an explicit type edge. Even a rejected method must
// keep that edge. Additional base-to-base clauses live in the API file.
func typeScriptContracts() []fixture {
	var out []fixture
	for _, ext := range []string{"ts", "tsx"} {
		use := "src/use." + ext
		add := func(id, api, impl, clause, methods string, extra ...cg.Document) {
			relation, parent, _ := strings.Cut(clause, " ")
			expected := []string{fmt.Sprintf("exact %s %s %s:Impl api/base.ts:%s", relation, relation, use, parent)}
			if parent == "Mid" {
				expected = append(expected, "exact extends extends api/base.ts:Mid api/base.ts:Base")
			}
			kind, basis := "implements", "interface_method"
			if relation == "extends" {
				kind, basis = "overrides", "base_method"
			}
			for _, target := range strings.Fields(methods) {
				_, name, _ := strings.Cut(target, ".")
				expected = append(expected, fmt.Sprintf("constrained %s %s %s:Impl.%s api/base.ts:%s", kind, basis, use, name, target))
			}
			docs := []cg.Document{document(use, impl), document("api/base.ts", api)}
			out = append(out, fixture{ext + "-contracts", id, append(docs, extra...), expected, checkTypeScriptContracts})
		}
		const useBase = "import {Base} from '../api/base';"
		const apply = useBase + "class Impl implements Base"
		const extend = useBase + "class Impl extends Base"
		const match = "implements Base"
		const override = "extends Base"
		const base = "export interface Base<T>{take(x:T):T; ok():number}"
		const methods = "{take(x:string){return x} ok(){return 0}}"
		const pair = "Base.take Base.ok"
		add("direct", "export interface Base{take(x:string):string}", apply+"{take(x:string){return x}}", match, "Base.take")
		add("namespace", "export interface Base<T>{take(x:T):T} export interface Mid<X> extends Base<X[]> {}",
			"import * as A from '../api/base';class Impl implements A.Mid<number>{take(x:number[]){return x}}", "implements Mid", "Base.take")
		add("reorder", "export interface Base<T,U>{take(x:T):U} export interface Mid<X,Y> extends Base<Y,X[]> {}",
			"import {Mid} from '../api/base';class Impl implements Mid<number,string>{take(x:string){return [1]}}", "implements Mid", "Base.take")
		add("alias", base, useBase+"type ID=string;class Impl implements Base<ID>"+methods, match, pair)
		add("wrong-argument", base, apply+"<number>"+methods, match, "Base.ok")
		add("renamed", "export interface Base{take<X>(x:X):X}", apply+"{take<Y>(x:Y){return x}}", match, "Base.take")
		add("wrong-generic", "export interface Base{take<X>(x:X):X}", apply+"{take<Y>(x:Y){return 1}}", match, "")
		add("shadow", "type ID=string;export interface Base{take(x:ID):ID}", useBase+"type ID=number;class Impl implements Base{take(x:ID):ID{return x}}", match, "")
		add("different-row", "interface Row{a:string} export interface Base{take(x:Row):void}", useBase+"interface Row{b:number} class Impl implements Base{take(x:Row){}}", match, "")
		add("same-shape", "type Row={value:number};export interface Base{take(x:Row):void}", apply+"{take(x:{value:number}){}}", match, "Base.take")
		add("inferred-return", "export interface Base{take():number}", apply+"{take(){return 'wrong'}}", match, "")
		add("overload", "export interface Base{take(x:number):void;take(x:string):void}", apply+"{take(x:number|string){}}", match, "")
		add("optional", "export interface Base{take?(x:string):void}", apply+"{take(x:string){}}", match, "Base.take")
		add("unrelated", "export interface Base{take():number;missing():void}", apply+"{take(){return 1}}const bad:Missing=0", match, "Base.take")
		add("missing", base, apply+"<Missing>"+methods, match, "Base.ok")
		add("missing-shape", "type Row={value:Missing};export interface Base{take(x:Row):void}", apply+"{take(x:{value:number}){}}", match, "")
		add("missing-callback", "export interface Base{take(x:(arg:Missing)=>string):void}", apply+"{take(x:(arg:number)=>string){}}", match, "")
		add("missing-array", "export interface Base<T>{take(x:T[]):void}", apply+"<Missing>{take(x:number[]){}}", match, "")
		add("missing-nested", "export interface Base<T>{take(x:{value:T}):void;ok():number}", apply+"<Missing>{take(x:{value:number}){} ok(){return 0}}", match, "Base.ok")
		const imported = "import type {Row} from '../api/row';" + apply + "<Row>" + methods
		add("partial", base, imported, match, "Base.ok")
		add("supplement", base, imported, match, pair, document("api/row.ts", "export type Row=string"))
		add("supplement-mismatch", base, imported, match, "Base.ok", document("api/row.ts", "export type Row=number"))
		add("override", "export class Base<T>{take(x:T):T{return x}} export class Mid<T> extends Base<T[]> {}",
			"import {Mid} from '../api/base';class Impl extends Mid<number>{override take(x:number[]){return x}}", "extends Mid", "Base.take")
		add("nearest", "export class Root{take(){}} export class Base extends Root{take(){}}", extend+"{take(){}}", override, "Base.take")
		nearest := &out[len(out)-1]
		nearest.expected = append(nearest.expected,
			"exact extends extends api/base.ts:Base api/base.ts:Root",
			"constrained overrides base_method api/base.ts:Base.take api/base.ts:Root.take")
		add("private", "export class Base{private take(){}}", extend+"{take(){}}", override, "")
		add("protected", "export class Base{protected take(){}}", extend+"{take(){}}", override, "Base.take")
		add("narrowed", "export class Base{take(){}}", extend+"{protected take(){}}", override, "")
		add("static", "export class Base{static take(){}}", extend+"{take(){}}", override, "")
		add("static-match", "export class Base{static take(){}}", extend+"{static take(){}}", override, "Base.take")
	}
	return out
}

func checkTypeScriptContracts(f fixture, g *cg.Graph) sample {
	return compareEdges(f, g, func(e cg.Relation) string {
		if e.Kind != cg.Implements && e.Kind != cg.Overrides && e.Kind != cg.Extends {
			return ""
		}
		a, _ := g.Node(e.Source)
		b, _ := g.Node(e.Target)
		basis := ""
		if len(e.Evidence) == 1 && e.Evidence[0].Confidence == e.Confidence {
			basis = e.Evidence[0].Basis
		}
		key := fmt.Sprintf("%s %s %s:%s %s:%s", e.Kind, basis, a.Location.Path, a.QualifiedName, b.Location.Path, b.QualifiedName)
		if e.Location.Path != a.Location.Path {
			return key + " wrong document"
		}
		if a.Kind == cg.Method && (b.Kind != cg.Method || a.NameLocation == nil || *a.NameLocation != e.Location ||
			b.NameLocation == nil || len(e.Evidence) != 1 || e.Evidence[0].Location == nil || *b.NameLocation != *e.Evidence[0].Location) {
			return key + " wrong method evidence"
		}
		return key
	})
}
