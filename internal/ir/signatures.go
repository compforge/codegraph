package ir

// Signature belongs to the declaring symbol, even when a call crosses a file
// boundary. Preserve unknown slots so positional arguments and results align.
type Signature struct {
	Parameters []Type
	Results    []Type
}
