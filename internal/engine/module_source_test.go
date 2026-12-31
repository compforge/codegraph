package engine

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

func sourceItem(t *testing.T, g *graph.Graph, kind pkg.NodeKind, path, name string) pkg.Node {
	t.Helper()
	var found []pkg.Node
	for _, n := range g.Nodes() {
		if n.Kind == kind && n.Location != nil && n.Location.Path == path && n.Name == name {
			found = append(found, n)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s %s %s: %+v", kind, path, name, found)
	}
	return found[0]
}
func edgeTo(t *testing.T, g *graph.Graph, from, to pkg.Node, kind pkg.RelationKind) pkg.Relation {
	t.Helper()
	for _, r := range g.RelationsFrom(from.ID, kind) {
		if r.Target == to.ID {
			return r
		}
	}
	t.Fatalf("missing %s %s -> %s: %+v", kind, from.Name, to.Name, g.RelationsFrom(from.ID))
	return pkg.Relation{}
}

// +case=Partial imports keep names; supplementation connects every source alias without renaming old nodes.
func TestSourceImportExportChain(t *testing.T) {
	ctx := context.Background()
	b, err := NewBatch("chain", Options{})
	if err != nil {
		t.Fatal(err)
	}
	app := Document{Path: "app.ts", Content: []byte("import { publicFoo as localFoo } from './facade'; function entry(){localFoo()}")}
	if _, err = b.addDocumentsSync(ctx, app); err != nil {
		t.Fatal(err)
	}
	old := b.Result()
	imp := sourceItem(t, old, pkg.Import, "app.ts", "localFoo")
	use := sourceReferences(old, pkg.Calls, "localFoo")[0]
	edgeTo(t, old, use, imp, pkg.BindsTo)
	if len(old.RelationsFrom(imp.ID, pkg.Aliases, pkg.Imports)) != 0 {
		t.Fatal("missing target invented")
	}
	if imp.Binding.ImportedName != "publicFoo" || imp.Binding.LocalName != "localFoo" || imp.Binding.Specifier != "./facade" {
		t.Fatal(imp)
	}
	if string(app.Content[imp.Location.StartByte:imp.Location.EndByte]) != "publicFoo as localFoo" {
		t.Fatal(imp.Location)
	}
	facade := Document{Path: "facade.ts", Content: []byte("export { foo as publicFoo } from './impl';")}
	impl := Document{Path: "impl.ts", Content: []byte("export function foo(){}")}
	if _, err = b.addDocumentsSync(ctx, facade, impl); err != nil {
		t.Fatal(err)
	}
	g := b.Result()
	exported := sourceItem(t, g, pkg.Export, "facade.ts", "publicFoo")
	origin := sourceItem(t, g, pkg.Export, "impl.ts", "foo")
	fn := g.Find("impl.ts", pkg.Function, "foo")[0]
	edgeTo(t, g, use, imp, pkg.BindsTo)
	edgeTo(t, g, imp, exported, pkg.Aliases)
	edgeTo(t, g, exported, origin, pkg.Aliases)
	edgeTo(t, g, origin, fn, pkg.Aliases)
	caller := g.Find("app.ts", pkg.Function, "entry")[0]
	edgeTo(t, g, caller, fn, pkg.Calls)
	if len(old.RelationsFrom(imp.ID, pkg.Aliases, pkg.Imports)) != 0 {
		t.Fatal("old publication mutated")
	}
	rows := query(t, g, `MATCH (:CallSite {referenceKind:'calls'})-[:binds_to]->(i:Import)-[:aliases]->(e:Export)-[:aliases]->(o:Export)-[:aliases]->(f:Function) RETURN i,e,o,f`, nil)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	// Query and typed projections must detach binding properties too.
	projected := rows[0]["i"].(pkg.Node)
	projected.Binding.LocalName = "changed"
	original, _ := g.Node(imp.ID)
	if original.Binding.LocalName != "localFoo" {
		t.Fatal(original)
	}
	full, _, err := Analyze(ctx, "chain", []Document{impl, app, facade}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(full.Nodes(), g.Nodes()) || !reflect.DeepEqual(full.Relations(), g.Relations()) {
		t.Fatal("input order changed graph")
	}
}

// +case=String names keep their own navigation item, even when the
// forwarded name is empty. The default clause has separate syntax.
// +link=component://docs/compiler/analysis.md#模块导出表
func TestSourceModuleStringAliases(t *testing.T) {
	g, _, err := Analyze(t.Context(), "names", []Document{
		{Path: "lib.ts", Content: []byte(`function run(){} export {run as "*"}; export default run`)},
		{Path: "api.ts", Content: []byte(`export {"*" as ""} from "./lib"`)},
		{Path: "app.ts", Content: []byte(`import {"" as Work} from "./api"; import Main, {default as Alias} from "./lib"; Work()`)},
	}, Options{Level: analysis.O2})
	if err != nil {
		t.Fatal(err)
	}
	work := sourceItem(t, g, pkg.Import, "app.ts", "Work")
	api := sourceItem(t, g, pkg.Export, "api.ts", "")
	star := sourceItem(t, g, pkg.Export, "lib.ts", "*")
	for _, n := range []pkg.Node{work, api, star, sourceItem(t, g, pkg.Import, "app.ts", "Alias")} {
		if n.Binding == nil || n.Binding.Form != "named" {
			t.Fatalf("expected named item %q: %+v", n.Name, n.Binding)
		}
	}
	if work.Binding.ImportedName != "" || api.Binding.ImportedName != "*" || api.Binding.ExportedName != "" || star.Binding.ExportedName != "*" {
		t.Fatal(work.Binding, api.Binding, star.Binding)
	}
	for _, n := range []pkg.Node{sourceItem(t, g, pkg.Import, "app.ts", "Main"), sourceItem(t, g, pkg.Export, "lib.ts", "default")} {
		if n.Binding == nil || n.Binding.Form != "default" {
			t.Fatalf("expected default item %q: %+v", n.Name, n.Binding)
		}
	}
	refs := sourceReferences(g, pkg.Calls, "Work")
	if len(refs) != 1 {
		t.Fatal(refs)
	}
	edgeTo(t, g, refs[0], work, pkg.BindsTo)
	edgeTo(t, g, work, api, pkg.Aliases)
	edgeTo(t, g, api, star, pkg.Aliases)
	edgeTo(t, g, star, sourceItem(t, g, pkg.Function, "lib.ts", "run"), pkg.Aliases)
}

func TestSourceModuleFormsAndTypeOnly(t *testing.T) {
	source := `import './side'; import type { A as B, C } from './types'; import * as ns from './lib'; export * from './lib'; export * as publicNS from './lib'; export /* public API */ type { B as PublicB };`
	g, _, err := Analyze(context.Background(), "forms", []Document{{Path: "a.ts", Content: []byte(source)}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	b := sourceItem(t, g, pkg.Import, "a.ts", "B")
	c := sourceItem(t, g, pkg.Import, "a.ts", "C")
	if b.ID == c.ID || !b.Binding.TypeOnly || !c.Binding.TypeOnly {
		t.Fatal(b, c)
	}
	rows := query(t, g, `MATCH (i:Import {typeOnly:true}) RETURN i`, nil)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	ex := sourceItem(t, g, pkg.Export, "a.ts", "PublicB")
	if ex.Binding == nil || !ex.Binding.TypeOnly || ex.NameLocation == nil ||
		source[ex.NameLocation.StartByte:ex.NameLocation.EndByte] != "PublicB" ||
		source[ex.Location.StartByte:ex.Location.EndByte] != "B as PublicB" {
		t.Fatalf("unexpected local export: %+v", ex)
	}
	edgeTo(t, g, ex, b, pkg.Aliases)
	for _, n := range g.Nodes() {
		if n.Binding == nil {
			continue
		}
		if n.Binding.Form == "side_effect" && n.Binding.LocalName != "" {
			t.Fatal(n)
		}
		if n.Binding.Form == "wildcard" && (n.Binding.LocalName != "" || n.Binding.ExportedName != "" || len(g.RelationsFrom(n.ID, pkg.Aliases)) != 0) {
			t.Fatal(n)
		}
		if len(g.RelationsTo(n.ID, pkg.Declares, pkg.Encloses, pkg.Contains)) != 0 {
			t.Fatal("module item polluted declarations", n)
		}
	}
	for _, n := range g.Find("a.ts", "", "") {
		if n.Kind == pkg.Import || n.Kind == pkg.Export {
			t.Fatal(n)
		}
	}
}

func TestSourceTypeScriptRequireImport(t *testing.T) {
	for _, tc := range []struct {
		path, source string
		typeOnly     bool
	}{
		{"app.ts", "import Lib = require('./lib'); function run(){ Lib.work() }", false},
		{"app.tsx", "import type Lib = require('./lib');", true},
	} {
		t.Run(tc.path, func(t *testing.T) {
			docs := []Document{{Path: tc.path, Content: []byte(tc.source)}, {Path: "lib.ts", Content: []byte("export function work(){}")}}
			g, _, err := Analyze(context.Background(), "require", docs, Options{})
			if err != nil {
				t.Fatal(err)
			}
			n := sourceItem(t, g, pkg.Import, tc.path, "Lib")
			if n.Binding == nil || n.Binding.Form != "namespace" || n.Binding.Specifier != "./lib" || n.Binding.TypeOnly != tc.typeOnly ||
				n.NameLocation == nil || tc.source[n.NameLocation.StartByte:n.NameLocation.EndByte] != "Lib" ||
				tc.source[n.Location.StartByte:n.Location.EndByte] != "Lib = require('./lib')" {
				t.Fatalf("unexpected import: %+v", n)
			}
			if !tc.typeOnly {
				edgeTo(t, g, sourceItem(t, g, pkg.Function, tc.path, "run"), sourceItem(t, g, pkg.Function, "lib.ts", "work"), pkg.Calls)
			}
		})
	}
}

func TestSourceTypeAndDecoratorRoles(t *testing.T) {
	for _, tc := range []struct{ path, source string }{
		{"a.py", "@route('/users')\nclass Child(Unknown):\n    pass\n"},
		{"a.ts", "@route('/users')\nclass Child extends Unknown implements Missing {}"},
		{"a.js", "@route('/users')\nclass Child extends Unknown {}"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			g, _, err := Analyze(context.Background(), "roles", []Document{{Path: tc.path, Content: []byte(tc.source)}}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			child := g.Find(tc.path, pkg.Class, "Child")[0]
			mods := sourceReferences(g, pkg.Decorates, "route")
			if len(mods) != 1 {
				t.Fatalf("modifiers: %+v", mods)
			}
			edgeTo(t, g, mods[0], child, pkg.Decorates)
			if len(g.RelationsFrom(mods[0].ID, pkg.BindsTo)) != 0 {
				t.Fatal("decorator target invented")
			}
			bases := sourceReferences(g, pkg.Extends, "Unknown")
			if len(bases) != 1 {
				t.Fatal(bases)
			}
			if len(g.RelationsFrom(bases[0].ID, pkg.BindsTo)) != 0 {
				t.Fatal("base target invented")
			}
			if tc.path == "a.ts" && len(sourceReferences(g, pkg.Implements, "Missing")) != 1 {
				t.Fatal("lost interface role")
			}
			if !strings.HasPrefix(tc.source[mods[0].Location.StartByte:mods[0].Location.EndByte], "@route") {
				t.Fatal(mods[0])
			}
		})
	}
}

func TestSourceDecoratorBindingAndDynamicBase(t *testing.T) {
	source := "def route(x):\n    pass\n@route('x')\nclass Child(factory(Base)):\n    pass\n"
	g, _, err := Analyze(context.Background(), "decorator", []Document{{Path: "a.py", Content: []byte(source)}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	mods := sourceReferences(g, pkg.Decorates, "route")
	if len(mods) != 1 {
		t.Fatal(mods)
	}
	edgeTo(t, g, mods[0], g.Find("a.py", pkg.Function, "route")[0], pkg.BindsTo)
	uses := sourceReferences(g, pkg.Extends, "factory(Base)")
	if len(uses) != 1 || len(g.RelationsFrom(uses[0].ID, pkg.BindsTo)) != 0 {
		t.Fatal(uses)
	}
}

func TestSourceItemsPreserveOpaqueSyntaxAndNestedExports(t *testing.T) {
	source := `import type Default from './types'; import type * as ns from './types'; export type { Item } from './types'; import(modulePath); export default makeValue(); namespace N { export const member = 1; }`
	g, _, err := Analyze(context.Background(), "syntax", []Document{{Path: "a.ts", Content: []byte(source)}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Default", "ns"} {
		if !sourceItem(t, g, pkg.Import, "a.ts", name).Binding.TypeOnly {
			t.Fatal(name)
		}
	}
	dynamic := sourceItem(t, g, pkg.Import, "a.ts", "modulePath")
	if dynamic.Binding.Form != "dynamic" || len(g.RelationsFrom(dynamic.ID, pkg.Imports, pkg.Aliases)) != 0 {
		t.Fatal(dynamic)
	}
	def := sourceItem(t, g, pkg.Export, "a.ts", "default")
	if def.Binding.LocalName != "" || len(g.RelationsFrom(def.ID, pkg.Aliases)) != 0 {
		t.Fatal(def)
	}
	member := sourceItem(t, g, pkg.Export, "a.ts", "member")
	ns := g.Find("a.ts", pkg.Namespace, "N")[0]
	edgeTo(t, g, ns, member, pkg.Exports)
	edgeTo(t, g, member, sourceItem(t, g, pkg.Variable, "a.ts", "member"), pkg.Aliases)
}

func TestSourcePythonImportItemLocations(t *testing.T) {
	source := "from external import first as one, first as two\nimport alpha as a, beta as b\n"
	g, _, err := Analyze(context.Background(), "imports", []Document{{Path: "a.py", Content: []byte(source)}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for local, item := range map[string]string{"one": "first as one", "two": "first as two", "a": "alpha as a", "b": "beta as b"} {
		n := sourceItem(t, g, pkg.Import, "a.py", local)
		if source[n.Location.StartByte:n.Location.EndByte] != item || n.NameLocation == nil || source[n.NameLocation.StartByte:n.NameLocation.EndByte] != local {
			t.Fatal(n)
		}
	}
}

func TestSourceDecoratorShadowing(t *testing.T) {
	docs := []Document{
		{Path: "lib.py", Content: []byte("def route(x):\n    pass\n")},
		{Path: "app.py", Content: []byte("import lib\ndef outer(lib):\n    @lib.route\n    def child():\n        pass\n")},
	}
	g, _, err := Analyze(context.Background(), "shadow", docs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	refs := sourceReferences(g, pkg.Decorates, "route")
	if len(refs) != 1 || len(g.RelationsFrom(refs[0].ID, pkg.BindsTo)) != 0 {
		t.Fatal(refs)
	}
	edgeTo(t, g, refs[0], sourceItem(t, g, pkg.Function, "app.py", "child"), pkg.Decorates)
}

// +case=Only admitted Go package sources contribute import targets, even
// alongside test packages, foreign modules and nested directories.
// +link=component://docs/ir/README.md#物理归属
func TestSourceGoImportPackageName(t *testing.T) {
	docs := []Document{
		{Path: "app.go", Content: []byte("package app\nimport (\"example/oddpath\"; ext \"external/mod\"; . \"external/dot\"; _ \"external/init\")\nfunc run(){ actual.Run(); ext.Work() }\n")},
		{Path: "oddpath/lib.go", Content: []byte("package actual\nfunc Run(){}")},
		{Path: "oddpath/lib_test.go", Content: []byte("package actual_test")},
		{Path: "oddpath/lib.py", Content: []byte("def run(): pass")},
		{Path: "oddpath/nested/item.go", Content: []byte("package nested")},
	}
	g, _, err := Analyze(context.Background(), "go-import", docs, Options{ModulePath: "example"})
	if err != nil {
		t.Fatal(err)
	}
	var actual, external pkg.Node
	for _, n := range g.Nodes() {
		if n.Kind == pkg.Import {
			if n.Binding.Specifier == "example/oddpath" {
				actual = n
			}
			if n.Binding.Specifier == "external/mod" {
				external = n
			}
		}
	}
	for spec, form := range map[string]string{"external/dot": "wildcard", "external/init": "side_effect"} {
		n := sourceItem(t, g, pkg.Import, "app.go", spec)
		if n.Binding == nil || n.Binding.Form != form || n.Binding.LocalName != "" || len(g.RelationsFrom(n.ID, pkg.Aliases)) != 0 {
			t.Fatalf("%s: %+v", spec, n.Binding)
		}
	}
	if actual.Binding == nil || actual.Binding.Form != "namespace" || actual.Binding.LocalName != "actual" || len(g.RelationsFrom(actual.ID, pkg.Aliases)) != 1 {
		t.Fatal(actual)
	}
	if external.Binding == nil || external.Binding.Form != "namespace" || external.Binding.LocalName != "ext" || len(g.RelationsFrom(external.ID, pkg.Aliases)) != 0 {
		t.Fatal(external)
	}
}

// +case=Source module items obey node, relation and evidence limits without replacing the last publication.
func TestSourceModuleBudgets(t *testing.T) {
	ctx := context.Background()
	docs := []Document{{Path: "lib.ts", Content: []byte("export function f(){}")}, {Path: "app.ts", Content: []byte("import { f as local } from './lib'; export { local as publicName }; local()")}}
	full, report, err := Analyze(ctx, "budget", docs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	evidence := 0
	for _, r := range full.Relations() {
		evidence += len(r.Evidence)
	}
	for name, opts := range map[string]Options{"nodes": {Resources: ResourcePolicy{MaxNodes: report.Nodes - 1}}, "relations": {Resources: ResourcePolicy{MaxRelations: report.Relations - 1}}, "evidence": {Resources: ResourcePolicy{MaxEvidence: evidence - 1}}} {
		t.Run(name, func(t *testing.T) {
			b, err := NewBatch("budget", opts)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = b.addDocumentsSync(ctx, docs[0]); err != nil {
				t.Fatal(err)
			}
			previous := b.Result()
			if _, err = b.addDocumentsSync(ctx, docs[1]); !errors.Is(err, ErrBuildBudget) {
				t.Fatal(err)
			}
			if b.Result() != previous {
				t.Fatal("failed budget published partial graph")
			}
		})
	}
}

func TestSourceWildcardPrecedenceAndCycles(t *testing.T) {
	docs := []Document{
		{Path: "a.ts", Content: []byte("export function foo(){}; export default foo;")},
		{Path: "b.ts", Content: []byte("export function foo(){}")},
		{Path: "facade.ts", Content: []byte("export * from './a'; export {foo} from './b'; export * from './cycle';")},
		{Path: "cycle.ts", Content: []byte("export * from './facade';")},
		{Path: "app.ts", Content: []byte("import {foo} from './facade'; import absentDefault from './facade'; foo();")},
	}
	g, _, err := Analyze(context.Background(), "wildcard", docs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	imp := sourceItem(t, g, pkg.Import, "app.ts", "foo")
	ex := sourceItem(t, g, pkg.Export, "facade.ts", "foo")
	edgeTo(t, g, imp, ex, pkg.Aliases)
	edgeTo(t, g, ex, sourceItem(t, g, pkg.Export, "b.ts", "foo"), pkg.Aliases)
	if len(g.RelationsFrom(imp.ID, pkg.Aliases)) != 1 || len(g.RelationsFrom(sourceItem(t, g, pkg.Import, "app.ts", "absentDefault").ID, pkg.Aliases)) != 0 {
		t.Fatal("wildcard overrode explicit export or forwarded default")
	}
}
