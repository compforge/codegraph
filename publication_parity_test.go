package codegraph

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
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
	expected := map[string]string{"ts/full": "7a8b4ec244d0fb251982dba6c6359b73915f5c2bcdb4322d0dc023212ad45744", "ts/analysis": "131590d5fcad5e19bc4c66c15c95f37771195c301efbffad0a3a30a35443dc85", "ts/references": "9d17b3bc61994f5b7575f8349808deaf42974c073caf3d9bb62b6961a4b7b05d", "ts/directories": "36d3c392e384bb5468a6d200cd6b8f8add40fce25d24f81b6b654c93d6404154", "ts/functions": "73e61e50952832d26e0350eb99b2af3e556e440f4d2d7b3cd9dc30c7a6d4f705", "python/full": "742c7fc55b38d66b105e72e583e9da3ae96fe1f47de4c058c04229c3141777e6", "python/analysis": "9006f63971a83d870778670d29c03370753e5e63f7335ce889d5d2b7e54a6ecc", "python/references": "876bdf602b851459ccc0d0e6671633684e311d210a8c62c8ae54e5f4f3523d60", "python/directories": "36d3c392e384bb5468a6d200cd6b8f8add40fce25d24f81b6b654c93d6404154", "python/functions": "ee06e196448d756e27e2365d4a07512e8ed9c4f2a85c75ee15e54b332cf17692", "go/full": "7cd94995a39a24512d0506b3c755523e980e245e42c5ea87903f6e8ffd59dd31", "go/analysis": "676c94e21ecedf9325dc81af77daf3b166f148d25ae07aef4aaf9be6fc04b752", "go/references": "6cbaf83ad87d95d6e36ba1a7a842b697dcda7c435a23cecdfe89721ac6c55aab", "go/directories": "36d3c392e384bb5468a6d200cd6b8f8add40fce25d24f81b6b654c93d6404154", "go/functions": "619bbb7dda169f225ffd2ace1b0512d99e584427dc40ca44dfb10ecd89f94fba"}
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
				}{g.Nodes(), g.Relations(), r.Diagnostics})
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
