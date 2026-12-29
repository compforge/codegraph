package codegraph

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

// +case:id=publication_parity,desc=`Pin semantic publication identities across language and admission modes`
func TestPublicationParity(t *testing.T) {
	cases := []struct {
		name string
		docs []Document
	}{
		{"ts", []Document{{Path: "target.ts", Content: []byte(`export function run() { return 1; }`)}, {Path: "app.ts", Content: []byte(`import {run} from './target'; export function handle() { const local = run(); return local; } class Box { value = run(); }`)}}},
		{"python", []Document{{Path: "lib.py", Content: []byte("def run():\n    return 1\n")}, {Path: "app.py", Content: []byte("from lib import run\ndef wrap(fn):\n    return fn\n@wrap\ndef handle():\n    local = run()\n    return local\n")}}},
		{"go", []Document{{Path: "app.go", Content: []byte("package app\ntype Box struct { Value int }\nfunc Run() int { return 1 }\nfunc Handle(b Box) int { local := Run(); return local + b.Value }\n")}}},
	}
	policies := []struct {
		name string
		p    *AdmissionPolicy
	}{{"full", nil}, {"analysis", AnalysisAdmission()}, {"references", &AdmissionPolicy{NodeKinds: []NodeKind{ReadSite, WriteSite, CallSite, TypeUse, CaptureSite, ResourceUse, DecoratorUse}}}, {"directories", &AdmissionPolicy{NodeKinds: []NodeKind{DirectoryNodeKind}}}, {"functions", &AdmissionPolicy{NodeKinds: []NodeKind{Function}}}}
	expected := map[string]string{
		"ts/full":            "d9cde69b5cc6a8ae40cbd858f6fcb3c60ed87df1e41ee9403ff302d4f0401341",
		"ts/analysis":        "4eebc4829a3f81c230ebdb15d8131749494596f7624e05bfbbec5f47e11d794e",
		"ts/references":      "f0523ced1cf2f0b721e08583a19709b8f6a2064a901d6ef69375c18ca82f590e",
		"ts/directories":     "36d3c392e384bb5468a6d200cd6b8f8add40fce25d24f81b6b654c93d6404154",
		"ts/functions":       "b335ccad99198c78c1ad7a26e42b04e6d06d0e172e4b53ff5feadabe7539fd0f",
		"python/full":        "80d3905da007c09bcf1066be6a9b28f5a93728db80aa85480572a669b54e5010",
		"python/analysis":    "5139e4109accc2c76e1b12b6f4cc12548eddf4e33646de23a77ef6d9f983e299",
		"python/references":  "f81c09d684a83cd751b475af238692f451e2ea97dbff00da12cbfc531fc1d304",
		"python/directories": "36d3c392e384bb5468a6d200cd6b8f8add40fce25d24f81b6b654c93d6404154",
		"python/functions":   "1df2868ff8f4fdf8b3e11c30ee45bf0d60c606afe8e770ca8da1a46ceea69b20",
		"go/full":            "540763ced8fbd22c7ae4b3e7661ba34eb32caf494f69bfe4c8b3d0dbe6c26b5b",
		"go/analysis":        "36a829a77bfbfe204fce03735cb859d54638509c659e7e13ed2796da1d72817c",
		"go/references":      "85cb1831f73028d294b70b7a7777cf5a8d1e1c48c2c1c175f52a8ff6ee3514a1",
		"go/directories":     "36d3c392e384bb5468a6d200cd6b8f8add40fce25d24f81b6b654c93d6404154",
		"go/functions":       "4c1f1483bce86aad897504d40ff57e1652fa88c44e9e8fa46bb368265125a417",
	}
	for _, tc := range cases {
		for _, policy := range policies {
			t.Run(tc.name+"/"+policy.name, func(t *testing.T) {
				g, r, err := Build(context.Background(), "parity", tc.docs, Options{Admission: policy.p})
				if err != nil {
					t.Fatal(err)
				}
				data, err := json.Marshal(struct {
					Nodes       []Node
					Relations   []Relation
					Diagnostics []Diagnostic
				}{g.Nodes(), g.Relations(), r.Gaps()})
				if err != nil {
					t.Fatal(err)
				}
				if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != expected[tc.name+"/"+policy.name] {
					t.Fatalf("publication changed: got %s, want %s", got, expected[tc.name+"/"+policy.name])
				}
			})
		}
	}
}

// +case=Changing the order of inputs, worker count or analysis depth preserves
// the identities of shared declarations and cross-document calls.
// +link=component://docs/resource.md#结构化身份与图-id
func TestPublicationIdentityAcrossBuilds(t *testing.T) {
	docs := documents(fixture(), "main.go", "helper.go", "lib/work.go")
	build := func(level AnalysisLevel, workers int) *Graph {
		t.Helper()
		g, _, err := Build(t.Context(), "identity", docs, Options{
			Level: level, ModulePath: "example.org/demo", Resources: ResourcePolicy{Concurrency: workers},
		})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	before := build(O2, 1)
	slices.Reverse(docs)
	after := build(O2, 4)
	if !reflect.DeepEqual(before.Nodes(), after.Nodes()) || !reflect.DeepEqual(before.Relations(), after.Relations()) {
		t.Fatal("input ordering or concurrency changed the graph")
	}
	entry := before.Find("main.go", Function, "Entry")
	work := before.Find("lib/work.go", Function, "Work")
	if len(entry) != 1 || len(work) != 1 {
		t.Fatal(entry, work)
	}
	calls := func(g *Graph) []string {
		var ids []string
		for _, r := range g.RelationsFrom(entry[0].ID, Calls) {
			if r.Target == work[0].ID {
				ids = append(ids, r.ID)
			}
		}
		slices.Sort(ids)
		return ids
	}
	want := calls(before)
	if len(want) != 2 || want[0] == want[1] {
		t.Fatal(want)
	}
	for _, level := range []AnalysisLevel{O0, O1} {
		g := build(level, 2)
		for _, id := range []string{entry[0].ID, work[0].ID} {
			if _, ok := g.Node(id); !ok {
				t.Fatalf("%s lost declaration %s", level, id)
			}
		}
		if level == O1 && !slices.Equal(calls(g), want) {
			t.Fatalf("call IDs changed at O1: %v", calls(g))
		}
	}
}
