package semantics_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/compforge/codegraph"
)

// +case=Saving a method in a same-named local changes the call evidence,
// even when the receiver and the selected declaration stay the same.
// +link=component://docs/pass.md#调用解析的证据
func TestGoSavedMethodCalls(t *testing.T) {
	const app = `package app
import "example.org/lib"
func Use(q lib.Queue) {
	q.Send()
	_, Send := q, q.Send
	Send()
	copy := Send
	copy()
	dispatch := lib.Queue.Send
	dispatch(q)
}`
	docs := []codegraph.Document{
		{Path: "app/use.go", Content: []byte(app)},
		{Path: "lib/queue.go", Content: []byte("package lib; type Queue struct{}; func (Queue) Send(){}")},
	}
	g, _, err := codegraph.Build(t.Context(), "saved-method", docs, codegraph.Options{ModulePath: "example.org"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"q.Send()":    "receiver_type",
		"Send()":      "callable_binding",
		"copy()":      "callable_binding",
		"dispatch(q)": "callable_binding",
	}
	for _, edge := range g.Relations() {
		if edge.Kind != codegraph.Calls || edge.Location.Path != "app/use.go" {
			continue
		}
		at := app[edge.Location.StartByte:edge.Location.EndByte]
		n, _ := g.Node(edge.Target)
		if n.Location.Path != "lib/queue.go" || n.QualifiedName != "Queue.Send" || edge.Confidence != codegraph.Constrained ||
			len(edge.Evidence) != 1 || edge.Evidence[0].Basis != want[at] {
			t.Errorf("%s: %s %s %+v", at, n.QualifiedName, edge.Confidence, edge.Evidence)
		}
		delete(want, at)
		checkDependencyEvidence(t, g, edge.ID)
	}
	if len(want) != 0 {
		t.Errorf("missing %v", want)
	}
}

func TestGoMemberReferenceReceivers(t *testing.T) {
	for _, tc := range []struct{ name, setup, expr, target string }{
		{"parameter", "", "box.Value", "Box.Value"},
		{"method-value", "", "box.Work", "Box.Work"},
		{"method-expression", "", "Box.Work", "Box.Work"},
		{"dereference", "", "(*box).Value", "Box.Value"},
		{"literal", "", "(Box{}).Value", "Box.Value"},
		{"new", "", "new(Box).Value", "Box.Value"},
		{"initialized", "local := &Box{};", "local.Value", "Box.Value"},
		{"alias-value", "local := box;", "local.Work", "Box.Work"},
		{"pointer-alias", "type Alias = *Box; var local Alias;", "local.Work", "Box.Work"},
		{"defined-pointer", "type Pointer *Box; var local Pointer;", "local.Value", "Box.Value"},
		{"alias-type", "type Alias = Box; var local Alias;", "local.Work", "Box.Work"},
		{"defined-type-field", "type Named Box; var local Named;", "local.Value", "Box.Value"},
		{"defined-type-method", "type Named Box; var local Named;", "local.Work", ""},
		{"shadow", "type Box struct{ Value int }; var local Box;", "local.Value", "Entry.Box.Value"},
		{"outer-type-identity", "local := box; type Box struct{ Wrong int };", "local.Value", "Box.Value"},
		{"generic", "local := Generic[int]{};", "local.Value", "Generic.Value"},
		{"interface", "var local Interface;", "local.Work", "Interface.Work"},
		{"defined-interface", "type Named Interface; var local Named;", "local.Work", "Interface.Work"},
		{"embedded-interface", "var local Combined;", "local.Work", "Interface.Work"},
		{"declared-return", "", "Make().Value", "Box.Value"},
		{"member-chain", "", "box.Child.Value", "Box.Value"},
		{"unknown-parameter", "", "unknown.Value", ""},
		{"builtin-spelling", "", "box.close", "Box.close"},
		{"deduplicate", "local := Box{}; local = Box{};", "local.Value", "Box.Value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := `package app
 const Value=1
 func Work(){}
 type Box struct{ Value int; Child *Box; close func() }
 func (b Box) Work(){}
 type Generic[T any] struct { Value T }
 type Interface interface{ Work() }
 type Combined interface{ Interface }
 func Make() Box{return Box{}}
 func Entry(box *Box, unknown any){ ` + tc.setup + ` _ = ` + tc.expr + ` }
 `
			g, _, err := codegraph.Build(context.Background(), "members", []codegraph.Document{{Path: "app.go", Content: []byte(source)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			selectorStart := strings.LastIndex(source, tc.expr) + strings.LastIndex(tc.expr, ".") + 1
			rows := query(t, g, `MATCH (source)-[r:reads]->(target) WHERE source.kind <> 'Reference' RETURN r,target`, nil)
			count := 0
			for _, row := range rows {
				edge, target := row["r"].(codegraph.Relation), row["target"].(codegraph.Node)
				if edge.Location.StartByte != selectorStart {
					continue
				}
				count++
				if target.QualifiedName != tc.target || edge.Confidence != codegraph.Constrained || edge.Evidence[0].Basis != "receiver_type" {
					t.Fatalf("unexpected member binding: %+v", row)
				}
			}
			if tc.target != "" {
				if count != 1 {
					t.Fatalf("member edges=%d, report=%+v", count, g.Report())
				}
			} else {
				if count != 0 {
					t.Fatal(rows)
				}
				localized := false
				for _, gap := range g.Report().Diagnostics {
					if gap.Code == "unresolved_reference" && gap.Location.StartByte == selectorStart {
						localized = true
					}
				}
				if !localized {
					t.Fatalf("missing member must retain a local diagnostic: %+v", g.Report())
				}
			}
		})
	}
}

func TestGoMemberReferencesImportedReload(t *testing.T) {
	ctx := context.Background()
	source := `package app
 import alias "example.org/types"
 func Entry(box *alias.Box){ _ = box.Value; _ = box.Work; _ = (*alias.Box).Work; _ = alias.Box.Work }
 `
	g, _, err := buildTestBuilder(ctx, "member-reload", []codegraph.Document{{Path: "app.go", Content: []byte(source)}}, codegraph.Options{ModulePath: "example.org"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		count := 0
		for _, row := range query(t, g.Result(), `MATCH (source)-[r:reads]->(target) WHERE source.kind <> 'Reference' RETURN r,target`, nil) {
			e, n := row["r"].(codegraph.Relation), row["target"].(codegraph.Node)
			if e.Location.Path == "app.go" && (n.Kind == codegraph.Field || n.Kind == codegraph.Method) {
				count++
				if e.Location.StartByte == strings.LastIndex(source, "Work") || e.Confidence != codegraph.Constrained || !strings.HasPrefix(n.Location.Path, "types/") {
					t.Fatal(row)
				}
			}
		}
		if count != want {
			t.Fatalf("member edges=%d want=%d", count, want)
		}
	}
	check(0)
	err = g.AddDocuments(ctx, codegraph.Document{Path: "types/types.go", Content: []byte("package model; type Box struct { Value int }")}, codegraph.Document{Path: "types/methods.go", Content: []byte("package model; func (b *Box) Work(){}")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = g.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	check(3)
}

func TestGoMemberReferencesScopeAndAmbiguity(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "use.go", Content: []byte("package app; func Entry(box *Box){ _ = box.Value }")},
		{Path: "a.go", Content: []byte("package app; type Box struct{ Value int }")},
		{Path: "b.go", Content: []byte("package app; type Box struct{ Value string }")},
		{Path: "other/box.go", Content: []byte("package other; type Box struct{ Value int }")},
		{Path: "extra_test.go", Content: []byte("package app; type Box struct{ Value int }")},
	}
	g, _, err := codegraph.Build(context.Background(), "ambiguous-members", docs, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Function {name:'Entry'})-[r:reads]->(target:Field) RETURN r,target`, nil)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for _, row := range rows {
		e, n := row["r"].(codegraph.Relation), row["target"].(codegraph.Node)
		if e.Confidence != codegraph.Constrained || (n.Location.Path != "a.go" && n.Location.Path != "b.go") {
			t.Fatal(row)
		}
	}
	limited, err := codegraph.NewBuilder("member-budget", codegraph.Options{MaxRelations: len(g.Relations()) - 1})
	if err != nil {
		t.Fatal(err)
	}
	if err = limited.AddDocuments(context.Background(), docs...); err != nil {
		t.Fatal(err)
	}
	if _, err = limited.Wait(context.Background()); err == nil || len(limited.Result().Nodes()) != 0 {
		t.Fatalf("member relations must respect atomic budget: %v", err)
	}
}

// +case=Only a unique shortest embedding path binds a selector, even when two paths lead to the same declaration.
// +link=component://docs/languages.md
func TestGoPromotedFieldSelection(t *testing.T) {
	for _, tc := range []struct{ name, fields, target string }{
		{"pointer", "*Base", "Base.Value"},
		{"direct", "Base; Value int", "Box.Value"},
		{"shallow", "Deep; Other", "Other.Value"},
		{"tie", "Base; Other", ""},
		{"diamond", "Left; Right", ""},
		{"aliases", "Base; Alias", ""},
		{"method-tie", "Base; WithMethod", ""},
		{"recursive", "*Box; Left", "Base.Value"},
		{"named", "Child Base", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := `package app
type Base struct { Value int }
type Alias = Base
type Other struct { Value int }
type Left struct { Base }
type Right struct { *Base }
type Deep struct { Left }
type WithMethod struct {}
func (WithMethod) Value() {}
type Box struct { ` + tc.fields + ` }
func Entry(b Box) { _ = b.Value }
`
			g, _, err := codegraph.Build(context.Background(), "embedding", []codegraph.Document{{Path: "app.go", Content: []byte(source)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH (:Function {name:'Entry'})-[r:reads]->(target) RETURN r,target`, nil)
			if tc.target == "" {
				if len(rows) != 0 {
					t.Fatal(rows)
				}
				for _, d := range g.Report().Diagnostics {
					if d.Code == "unresolved_reference" && d.Location.StartByte == strings.LastIndex(source, "Value") {
						return
					}
				}
				t.Fatal("missing selector diagnostic", g.Report())
			}
			if len(rows) != 1 || rows[0]["target"].(codegraph.Node).QualifiedName != tc.target {
				t.Fatal(rows, g.Report())
			}
		})
	}
}

// +case=A type switch narrows only the guard binding in a single non-nil case. Promoted fields retain their defining package and type.
func TestGoTypeSwitchPromotedFields(t *testing.T) {
	source := `package app
import m "example.org/model"
func Entry(x any) {
	switch v := x.(type) {
	case *m.Alias:
		alias := v
		alias.Child.Value = 1
		_ = v.private
		{ v := m.Other{}; _ = v.Child }
		_ = v.Child
	case m.Other:
		_ = v.Child
	case m.Box, m.Third:
		_ = v.Child
	case nil:
		_ = v.Child
	default:
		_ = v.Child
	}
	_ = m.Box{Child: 0}
}
`
	g, _, err := codegraph.Build(context.Background(), "switch", []codegraph.Document{
		{Path: "app.go", Content: []byte(source)},
		{Path: "model/base.go", Content: []byte("package model; type hidden struct { Child Leaf; private int }; type Leaf struct { Value int }")},
		{Path: "model/types.go", Content: []byte("package model; type Box struct { *hidden }; type Alias = Box; type Other struct { Child int }; type Third struct { Child int }")},
	}, codegraph.Options{ModulePath: "example.org"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[int]string{
		"reads":  {7: "hidden.Child", 9: "Other.Child", 10: "hidden.Child", 12: "Other.Child"},
		"writes": {7: "Leaf.Value"},
	}
	for kind, lines := range want {
		for _, row := range query(t, g, `MATCH (:Function {name:'Entry'})-[r:`+kind+`]->(target:Field) RETURN r,target`, nil) {
			e, n := row["r"].(codegraph.Relation), row["target"].(codegraph.Node)
			if lines[e.Location.Line] != n.QualifiedName || e.Confidence != codegraph.Constrained {
				t.Errorf("unexpected %s at line %d to %s", kind, e.Location.Line, n.QualifiedName)
			}
			delete(lines, e.Location.Line)
		}
		if len(lines) != 0 {
			t.Errorf("missing %s at %v", kind, lines)
		}
	}
}

// +case=A channel receive needs the checker to select the right method.
// Rebuilding with its missing package must also bind the copied method,
// without consulting test-only declarations or a same-named local type.
// +link=component://docs/languages.md#go
func TestGoCheckerPartialCompilation(t *testing.T) {
	const app = `package app
import m "example.org/lib"
type Decoy struct{}
func (Decoy) Run(){}
func Use(in <-chan m.Job){
//line synthetic.go:100
 (<-in).Run()
 job := <-in
 f := job.Run
 f()
 _ = job.Name
}`
	const lib = "package model; type Base struct{Name string}; func (Base) Run(){}; type Job struct{Base}"
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		b, _, err := buildTestBuilder(t.Context(), "receive", []codegraph.Document{
			{Path: "app/use.go", Content: []byte(app)},
			{Path: "lib/mock_test.go", Content: []byte("package model; func (Job) Run(){}")},
		}, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		before := b.Result()
		if _, err := addDocumentsSync(b, t.Context(), codegraph.Document{Path: "lib/job.go", Content: []byte(lib)}); err != nil {
			t.Fatal(err)
		}
		for _, edge := range before.Relations() {
			if target, _ := before.Node(edge.Target); edge.Kind == codegraph.Calls && edge.Location.Path == "app/use.go" && target.Location.Path == "lib/mock_test.go" {
				t.Fatal(edge)
			}
		}
		g := b.Result()
		want := map[string]string{"(<-in).Run()": "Base.Run", "f()": "Base.Run", "Name": "Base.Name"}
		for _, edge := range g.Relations() {
			if edge.Kind != codegraph.Calls && edge.Kind != codegraph.Reads || edge.Location.Path != "app/use.go" {
				continue
			}
			at := app[edge.Location.StartByte:edge.Location.EndByte]
			if edge.Kind == codegraph.Reads && at != "Name" {
				continue
			}
			n, _ := g.Node(edge.Target)
			if n.Location.Path != "lib/job.go" || n.QualifiedName != want[at] || edge.Confidence != codegraph.Constrained {
				t.Fatalf("%s %q: %+v -> %+v", level, at, edge, n)
			}
			if edge.Kind == codegraph.Calls {
				basis := "inherited_method"
				if at == "f()" {
					basis = "callable_binding"
				}
				if len(edge.Evidence) != 1 || edge.Evidence[0].Basis != basis {
					t.Fatal(edge)
				}
			}
			delete(want, at)
			checkDependencyEvidence(t, g, edge.ID)
		}
		if len(want) > 0 {
			t.Fatalf("%s missing %v: %v", level, want, g.Report().Diagnostics)
		}
	}
}

// +case=An unavailable import does not erase independent selections.
// Charging both selector sites is required even when they name one method.
// +link=component://docs/compiler.md#go-成员选择
func TestGoCheckerSelectionBudget(t *testing.T) {
	const src = `package app
import _ "example.org/missing"
type Job struct{}
func (Job) Run(){}
func Use(in <-chan Job){ (<-in).Run(); (<-in).Run() }`
	docs := []codegraph.Document{{Path: "app.go", Content: []byte(src)}}
	opts := codegraph.Options{ModulePath: "example.org"}
	g, _, err := codegraph.Build(t.Context(), "partial", docs, opts)
	if err != nil {
		t.Fatal(err)
	}
	if rows := query(t, g, "MATCH (:Function {name:'Use'})-[:calls]->(:Method {name:'Run'}) RETURN 1", nil); len(rows) != 2 {
		t.Fatalf("calls=%d", len(rows))
	}
	opts.Analysis.TypeSteps = 2 // Enough for one query and its candidate.
	g, _, err = codegraph.Build(t.Context(), "limited", docs, opts)
	var limit *codegraph.BuildBudgetError
	if g != nil || !errors.As(err, &limit) || limit.Resource != "TypeSteps" {
		t.Fatalf("expected atomic type budget failure, got %v", err)
	}
}

// +case=The SDK flattens a method set. Every contributing declaration
// must still have a cross-file dependency for both a call and a value.
// +link=component://docs/compiler.md#go-成员选择
func TestGoInterfaceMethodOrigins(t *testing.T) {
	for _, tc := range []struct {
		name, bases, receiver string
		want                  []string
	}{
		{"forward", "A[int]; B", "lib.Both", []string{"A.Run", "B.Run"}},
		{"reverse", "B; A[int]", "lib.Both", []string{"A.Run", "B.Run"}},
		{"alias-forward", "Anon; B", "lib.Alias", []string{"Anon.Run", "B.Run"}},
		{"alias-reverse", "B; Anon", "lib.Alias", []string{"Anon.Run", "B.Run"}},
		{"alias-explicit", "Anon; B; Run(int)", "lib.Alias", []string{"Alias.Run"}},
		{"explicit", "A[int]; B; Run(int)", "lib.Both", []string{"Both.Run"}},
		{"diamond", "Left; Right", "lib.Both", []string{"A.Run"}},
		{"branch", "Local; Right", "lib.Both", []string{"Local.Run", "A.Run"}},
		{"promoted", "A[int]; B", "*lib.Wrapper", []string{"A.Run", "B.Run"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docs := []codegraph.Document{
				{Path: "lib/a.go", Content: []byte("package lib; type A[T any] interface{Run(T)}; type Anon = interface{Run(int)}")},
				{Path: "lib/b.go", Content: []byte("package lib; type B interface{Run(int)}")},
				{Path: "lib/types.go", Content: []byte("package lib\n" +
					"type Left interface{A[int]}\ntype Right interface{A[int]}\n" +
					"type Local interface{A[int]; Run(int)}\n" +
					"type Alias = interface{" + tc.bases + "}\n" +
					"type Both interface{" + tc.bases + "}\ntype Wrapper struct{Both}")},
				{Path: "app/use.go", Content: []byte("package app; import \"example.org/lib\"; func Use(in <-chan " + tc.receiver + "){ x := <-in; x.Run(1); _ = x.Run }")},
			}
			for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
				g, _, err := codegraph.Build(t.Context(), "origins", docs, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
				if err != nil {
					t.Fatal(err)
				}
				want := map[string]bool{}
				for _, name := range tc.want {
					want["calls "+name] = true
					want["reads "+name] = true
				}
				for _, edge := range g.Relations() {
					if edge.Location.Path != "app/use.go" || edge.Kind != codegraph.Calls && edge.Kind != codegraph.Reads {
						continue
					}
					n, _ := g.Node(edge.Target)
					key := string(edge.Kind) + " " + n.QualifiedName
					if !want[key] || edge.Confidence != codegraph.Constrained {
						t.Fatalf("%s unexpected %s: %+v", level, key, edge)
					}
					basis := "receiver_type"
					if n.QualifiedName != "Both.Run" && n.QualifiedName != "Alias.Run" {
						basis = "inherited_method"
					}
					if edge.Kind == codegraph.Calls && (len(edge.Evidence) != 1 || edge.Evidence[0].Basis != basis) {
						t.Fatal(edge)
					}
					delete(want, key)
					checkDependencyEvidence(t, g, edge.ID)
				}
				if len(want) > 0 {
					t.Errorf("%s missing %v", level, want)
				}
			}
		})
	}
}

// +case=Admitting another interface adds one source to the same selection.
// An exhausted budget must preserve the previous publication.
// +link=component://docs/compiler.md#go-成员选择
func TestGoInterfaceOriginBudget(t *testing.T) {
	const use = "package app; type A interface{Run()}; type Both interface{A; B}; func Use(in <-chan Both){ (<-in).Run() }"
	late := codegraph.Document{Path: "b.go", Content: []byte("package app; type B interface{Run()}")}
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		for _, steps := range []int{2, 3} {
			opts := codegraph.Options{Level: level}
			opts.Analysis.TypeSteps = steps
			b, _, err := buildTestBuilder(t.Context(), "partial", []codegraph.Document{{Path: "use.go", Content: []byte(use)}}, opts)
			if err != nil {
				t.Fatal(err)
			}
			before := b.Result()
			const calls = "MATCH (:Function {name:'Use'})-[:calls]->(:Method {name:'Run'}) RETURN 1"
			if len(query(t, before, calls, nil)) != 1 {
				t.Fatal(before.Report())
			}
			_, err = addDocumentsSync(b, t.Context(), late)
			if steps == 2 {
				var limit *codegraph.BuildBudgetError
				if !errors.As(err, &limit) || limit.Resource != "TypeSteps" || b.Result() != before {
					t.Fatalf("%s expected atomic TypeSteps failure, got %v", level, err)
				}
			} else if err != nil || len(query(t, b.Result(), calls, nil)) != 2 {
				t.Fatalf("%s expected both declarations after admission, got %v, %v", level, err, b.Report())
			}
		}
	}
}

// +case=Anonymous methods with no declaration in the graph do not
// exhaust the evidence available for the one mapped interface method.
// +link=component://docs/compiler.md#go-成员选择
func TestGoInterfaceOriginEvidence(t *testing.T) {
	const prefix = "package app; type A interface{Run()}; type Both interface{A;"
	const suffix = "}; func Use(x Both){x.Run()}"
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		opts := codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()}
		docs := []codegraph.Document{{Path: "app/app.go", Content: []byte(prefix + suffix)}}
		opts.Analysis.Evidence = 24 // Includes headroom for temporary candidates during binding.
		_, baseline, err := codegraph.Build(t.Context(), "single", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		docs[0].Content = []byte(prefix + strings.Repeat("interface{Run()};", 12) + suffix)
		g, report, err := codegraph.Build(t.Context(), "embedded", docs, opts)
		if err != nil {
			t.Fatal(level, err)
		}
		rows := query(t, g, "MATCH (:Function {name:'Use'})-[:calls]->(:Method {name:'Run'}) RETURN 1", nil)
		if len(rows) != 1 || report.Analysis.Evidence != baseline.Analysis.Evidence {
			t.Fatalf("%s calls=%d evidence=%d want=%d", level, len(rows), report.Analysis.Evidence, baseline.Analysis.Evidence)
		}
	}
}
