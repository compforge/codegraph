package ir

// ExportKey distinguishes an unenumerated wildcard from a named
// export, including the empty string allowed by ECMAScript.
type ExportKey struct {
	Path, Name string
	Wildcard   bool
}

// ExportBoundary records where forwarding stopped without a declaration.
// Multiple routes can reach different boundaries. None supplies a target.
type ExportBoundary uint8

const (
	ExportExternal ExportBoundary = 1 << iota
	ExportUnavailable
	ExportOpaque
)

// ExternalSymbol identifies the original name across forwarding aliases.
// A type-only route permits type queries but cannot supply a runtime value.
type ExternalSymbol struct {
	Module, Name string
	TypeOnly     bool
}

// ExportRule contributes a public source item, a local declaration or a
// forwarding route. A named item shadows wildcards even without a target.
type ExportRule struct {
	Key               ExportKey
	Boundary          ExportBoundary
	External          ExternalSymbol
	Item, Declaration Ref
	Space             BindingSpace
	From              ExportKey
	Confidence        Confidence
	TypeOnly          bool
	Exclude           string // a wildcard can omit a public name
}

// ExportBinding preserves navigation independently of terminal lookup.
// Type queries can inspect values across type-only boundaries. Runtime
// value uses require at least one unrestricted route to the declaration.
type ExportBinding struct {
	Boundary                     ExportBoundary
	External                     []ExternalSymbol
	Items, Declarations          []BindingTarget
	Types, QueriedValues, Values []BindingTarget
}

// ExportSolution borrows the last successful pass's immutable rules and
// bindings. Proof counts preserve the evidence budget for reused documents.
type ExportSolution struct {
	Rules    []ExportRule
	Bindings map[ExportKey]ExportBinding
	Proofs   map[string]int
}

func (g *Graph) AddExport(rule ExportRule, limit int) error {
	if g.Remaining(limit) <= 0 {
		return ErrEvidenceLimit
	}
	g.Preparation.ExportRules = append(g.Preparation.ExportRules, rule)
	g.proofs++
	return nil
}

func (g *Graph) RecordExports(bindings map[ExportKey]ExportBinding, proofs int) {
	g.Index.Exports = bindings
	g.proofs += proofs
}
