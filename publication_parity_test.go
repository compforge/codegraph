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
	expected := map[string]string{"ts/full": "1d7923080338618c8192b810b0ef793b7041c5e19e3fe9fe7bd372789b46d7ba", "ts/analysis": "84c9491719b2e9a4e42fe3b2fc91e3db6e4f30ee46126f7b44694b70965e4c07", "ts/references": "9d17b3bc61994f5b7575f8349808deaf42974c073caf3d9bb62b6961a4b7b05d", "ts/directories": "36d3c392e384bb5468a6d200cd6b8f8add40fce25d24f81b6b654c93d6404154", "ts/functions": "73e61e50952832d26e0350eb99b2af3e556e440f4d2d7b3cd9dc30c7a6d4f705", "python/full": "d516d455e8537747b627c03cd16c91bdfa8fc6a6b72e72bb27845c64eb151647", "python/analysis": "7e1eb2f6d0f639b2217323b4ba2012b01ce47851af1a48802eeac67cdd128851", "python/references": "876bdf602b851459ccc0d0e6671633684e311d210a8c62c8ae54e5f4f3523d60", "python/directories": "36d3c392e384bb5468a6d200cd6b8f8add40fce25d24f81b6b654c93d6404154", "python/functions": "ee06e196448d756e27e2365d4a07512e8ed9c4f2a85c75ee15e54b332cf17692", "go/full": "bb0617652c971c7b7b292111447fa4f7f688f6ff9cf0b533357b4f81f6aaaaf5", "go/analysis": "0566ce1cb7a72cbf59e08c29bbb8755f2d2ade4582469594533def2583ba5753", "go/references": "6cbaf83ad87d95d6e36ba1a7a842b697dcda7c435a23cecdfe89721ac6c55aab", "go/directories": "36d3c392e384bb5468a6d200cd6b8f8add40fce25d24f81b6b654c93d6404154", "go/functions": "619bbb7dda169f225ffd2ace1b0512d99e584427dc40ca44dfb10ecd89f94fba"}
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
