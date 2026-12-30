package ir

// Signature belongs to an individual declaration. Overloads can share a
// symbol while retaining different parameter and result slots.
// +link=component://docs/compiler/analysis.md#按需读取签名
type Signature struct {
	Parameters []Type // fixed positions
	Results    []Type
}

// Signature borrows the declaration's contract until FinishPreparation.
// A nil signature has not been supplied. A known signature may have zero slots.
func (n Node) Signature() *Signature { return n.signature }

// +spec=Keep the declaration's symbolic types independent of call-site
// substitutions. Never redirect an overload to its implementation.
// +link=component://docs/ir/README.md#声明签名
func (x *Index) RecordSignature(ref Ref, sig Signature) *Signature {
	n, ok := x.Nodes[ref]
	if !ok || !ref.IsDeclaration() {
		return nil
	}
	if n.signature == nil {
		n.signature = &sig
		x.Nodes[ref] = n
	}
	return n.signature
}

// Parameter selects a fixed slot. A rest position needs type evaluation.
func (s Signature) Parameter(slot int) Type {
	if slot < 0 || slot >= len(s.Parameters) {
		return Type{}
	}
	return s.Parameters[slot]
}

// Result reads a fixed result slot without shifting past unknown types.
func (s Signature) Result(slot int) Type {
	if slot < 0 || slot >= len(s.Results) {
		return Type{}
	}
	return s.Results[slot]
}
