package graph

import "fmt"

// Level describes a requested depth or the depth established for one element.
// Preserve the public spelling in requests, reports and encoded snapshots.
type Level string

const (
	// Unknown marks an element that has not been evaluated.
	Unknown Level = ""
	// O0 builds declaration structure without resolving uses.
	O0 Level = "O0"
	// O1 prioritizes cross-document dependencies. Local references and
	// source occurrence navigation may be incomplete.
	O1 Level = "O1"
	// O2 derives all supported dependencies and source occurrences.
	O2 Level = "O2"
)

// Validate checks an explicit level after applying defaults.
func (level Level) Validate() error {
	switch level {
	case O0, O1, O2:
		return nil
	default:
		return fmt.Errorf("unknown analysis level %q (want O0, O1 or O2)", level)
	}
}
