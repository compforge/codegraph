package pkg

import "io"

// CompilerDebug selects diagnostics for one compilation. Writers are
// synchronous and caller-owned. A write error fails the compilation.
type CompilerDebug struct {
	VerifyPhases bool      // Check semantic invariants at phase boundaries.
	Trace        io.Writer // Pass times, work deltas and Callers import decisions.
	Dump         io.Writer // Textual IR snapshots after completed phases.
	DumpAfter    string    // Exact phase name. Empty selects all phases.
	Path         string    // Restrict dumps to one source document.
}
