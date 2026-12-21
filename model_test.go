package codegraph

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// All tiers must survive publication, properties, relation values and paths.
func TestConfidencePublicationAndQuery(t *testing.T) {
	ctx := context.Background()
	g, _, err := Build(ctx, "tiers", []Document{
		{Path: "a.go", Content: []byte("package a;type I interface { Run(Missing) };type Box struct{};func(Box) Run(Missing){};func work(){};func entry(b Box){work();b.Run(nil)}")},
		{Path: "a.ts", Content: []byte("class Box { run() {} };function entry(x: any) { x.run(); }")},
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	found := map[Confidence]bool{}
	originals := map[string]Relation{}
	for _, r := range g.Relations() {
		var derived Confidence
		for _, e := range r.Evidence {
			if !e.Confidence.Valid() {
				t.Fatal(e)
			}
			derived = derived.Stronger(e.Confidence)
		}
		if !r.Confidence.Valid() || r.Confidence != derived {
			t.Fatal(r)
		}
		found[r.Confidence] = true
		originals[r.ID] = r
	}
	if len(found) != 3 || !found[Exact] || !found[Constrained] || !found[Speculative] {
		t.Fatal(found)
	}
	rows, err := g.Query(ctx, "MATCH ()-[r]->() WHERE r.kind <> 'depends_on' RETURN r, r.confidence AS confidence, r.evidenceData AS evidence", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		r := row["r"].(Relation)
		var proof []Evidence
		if err := json.Unmarshal([]byte(row["evidence"].(string)), &proof); err != nil {
			t.Fatal(err)
		}
		if row["confidence"] != string(r.Confidence) || !reflect.DeepEqual(proof, r.Evidence) || !reflect.DeepEqual(r, originals[r.ID]) {
			t.Fatal(row)
		}
	}
	rows, err = g.Query(ctx, "MATCH ()-[r]->() WHERE r.kind <> 'depends_on' AND r.confidence IN ['exact', 'constrained'] RETURN r", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, r := range originals {
		if r.Confidence.AtLeast(Constrained) {
			want++
		}
	}
	if len(rows) != want {
		t.Fatalf("threshold query: got %d want %d", len(rows), want)
	}
	for _, row := range rows {
		if !row["r"].(Relation).Confidence.AtLeast(Constrained) {
			t.Fatal(row)
		}
	}
	rows, err = g.Query(ctx, "MATCH p=()-[:calls*1..1]->() RETURN p", nil)
	if err != nil || len(rows) == 0 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		for _, r := range row["p"].(Path).Relations {
			if !reflect.DeepEqual(r, originals[r.ID]) {
				t.Fatal(r)
			}
		}
	}
}

// +case=`Constrained edges coexist with exact edges and locally unresolved references`
func TestCandidateEvidenceAndUnresolvedLocations(t *testing.T) {
	source := "import './lib';\nimport './missing';\nfunction target() {}\nfunction entry() { target(); unknown(); }\n"
	g, report, err := Build(context.Background(), "rev", []Document{
		{Path: "app.ts", Content: []byte(source)},
		{Path: "lib.ts", Content: []byte("export function work() {}")},
		{Path: "lib.js", Content: []byte("export function work() {}")},
	}, Options{})
	report.Diagnostics = withoutReferenceDiagnostics(report.Diagnostics)
	if err != nil || len(report.Diagnostics) != 2 {
		t.Fatal(report, err)
	}
	for _, d := range report.Diagnostics {
		if d.Subject != RelationsSubject || d.Location.Path != "app.ts" || d.Location.EndByte <= d.Location.StartByte {
			t.Fatalf("unlocalized relation gap: %+v", d)
		}
		switch d.Code {
		case "unresolved_import":
			if d.Relation != Imports || d.Location.Line != 2 {
				t.Fatal(d)
			}
		case "unresolved_call":
			if d.Relation != Calls || d.Location.Line != 4 || !strings.Contains(source[d.Location.StartByte:d.Location.EndByte], "unknown") {
				t.Fatal(d)
			}
		default:
			t.Fatalf("candidate edges must not also become coverage gaps: %+v", d)
		}
	}
	imports := g.RelationsFrom(DocumentID("app.ts"), Imports)
	if len(imports) != 2 {
		t.Fatal(imports)
	}
	for _, edge := range imports {
		if edge.Confidence != Constrained || edge.Evidence[0].Basis == "" {
			t.Fatal(edge)
		}
	}
	entry := g.Find("app.ts", Function, "entry")
	if len(entry) != 1 {
		t.Fatal(entry)
	}
	calls := g.RelationsFrom(entry[0].ID, Calls)
	if len(calls) != 1 || calls[0].Confidence != Exact {
		t.Fatalf("unresolved call contaminated exact call: %+v", calls)
	}
}

func withoutReferenceDiagnostics(diagnostics []Diagnostic) []Diagnostic {
	out := make([]Diagnostic, 0, len(diagnostics))
	for _, d := range diagnostics {
		if d.Code != "unresolved_reference" {
			out = append(out, d)
		}
	}
	return out
}

func TestEvidenceBudgetIsAtomic(t *testing.T) {
	g, _ := NewBuilder("budget", Options{MaxEvidence: 1})
	if err := g.AddDocuments(context.Background(), Document{Path: "a.go", Content: []byte("package a;func f(){}")}); err != nil {
		t.Fatal(err)
	}
	_, err := g.Wait(context.Background())
	if !errors.Is(err, ErrBuildBudget) || len(g.Result().Nodes()) != 0 {
		t.Fatal(err, g.Result().Nodes())
	}
}
