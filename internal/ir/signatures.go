package ir

// Signature belongs to the declaring symbol, even when a call crosses a file
// boundary. Preserve unknown slots so positional arguments and results align.
// +link=component://docs/compiler/analysis.md#按需读取签名
type Signature struct {
	Parameters []Type // fixed positions
	Results    []Type
}

// Parameter selects a fixed slot. A rest position needs type evaluation.
func (s Signature) Parameter(slot int) Type {
	if slot < 0 || slot >= len(s.Parameters) {
		return Type{}
	}
	return s.Parameters[slot]
}

// Result preserves the distinction between one result and no usable contract.
func (s Signature) Result() Type {
	if len(s.Results) == 1 {
		return s.Results[0]
	}
	return Type{}
}
