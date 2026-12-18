package ir

// ExportKey identifies a public name in one document. An empty name
// represents a wildcard only in a forwarding rule.
type ExportKey struct{ Path, Name string }

// ExportRule contributes a public source item, a local declaration or a
// forwarding route. A named item shadows wildcards even without a target.
type ExportRule struct {
	Key               ExportKey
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
	Items, Declarations          []BindingTarget
	Types, QueriedValues, Values []BindingTarget
}

func (g *Graph) AddExport(rule ExportRule, limit int) error {
	if g.Remaining(limit) <= 0 {
		return ErrEvidenceLimit
	}
	g.ExportRules = append(g.ExportRules, rule)
	g.proofs++
	return nil
}

func (g *Graph) RecordExports(bindings map[ExportKey]ExportBinding, proofs int) {
	g.Index.Exports = bindings
	g.proofs += proofs
}
