package ir

import "testing"

// +case=Overload declarations share a symbol, but each owns its signature.
// Missing slots cannot move later results or be filled by a call-site type.
// +link=component://docs/ir/README.md#声明签名
func TestDeclarationSignatures(t *testing.T) {
	const path = "api.ts"
	d := Declaration{Kind: "function", Name: "read", Parent: -1}
	f := Facts{Path: path, Declarations: []Declaration{d, d, d}, DeclarationGroups: [][]int{{0, 1, 2}}}
	g := NewGraph(NewAnalysisScope(map[string]Facts{path: f}), Limits{})
	if err := g.Index.DeclareSources(t.Context(), g.Scope.Names); err != nil {
		t.Fatal(err)
	}
	impl, first, second := DeclarationRef(path, 0), DeclarationRef(path, 1), DeclarationRef(path, 2)
	x := g.Index
	x.RecordSignature(first, Signature{Parameters: []Type{{Intrinsic: String}}})
	x.RecordSignature(second, Signature{Parameters: []Type{{Intrinsic: Number}}})
	x.RecordSignature(first, Signature{Parameters: []Type{{Intrinsic: Boolean}}})
	if x.Nodes[impl].Signature() != nil || x.Nodes[first].Signature().Parameter(0).Intrinsic != String || x.Nodes[second].Signature().Parameter(0).Intrinsic != Number {
		t.Fatal("signature crossed declaration boundaries")
	}
	x.RecordSignature(impl, Signature{})
	if x.Nodes[impl].Signature() == nil {
		t.Fatal("lost empty signature")
	}
	g.FinishPreparation()
	for ref, n := range x.Nodes {
		if n.Signature() != nil {
			t.Fatalf("signature retained on %v", ref)
		}
	}
}

// +case=An unavailable first result leaves the following result in slot one.
func TestSignatureUnknownSlots(t *testing.T) {
	sig := Signature{Results: []Type{{}, {Intrinsic: Number}}}
	if sig.Result(0).Known() || sig.Result(1).Intrinsic != Number || sig.Result(2).Known() {
		t.Fatal("result position changed")
	}
}
