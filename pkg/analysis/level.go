package analysis

import "fmt"

// Level selects the depth of semantic analysis independently of
// admission and resource limits. Sessions default to O2. Requests with
// no level inherit the session level.
type Level string

const (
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
