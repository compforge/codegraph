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

// ExportTable indexes solved names for importers. The graph retains each
// source hop even when several routes lead to the same declaration.
// +link=component://docs/ir/README.md#导出完整性
type ExportTable map[ExportKey]*ExportBinding

// ExportBinding preserves navigation independently of terminal lookup.
// Type queries can inspect values across type-only boundaries. Runtime
// value uses require at least one unrestricted route to the declaration.
type ExportBinding struct {
	Proofs   int // distinct facts before projection into overlapping lookup spaces
	Boundary ExportBoundary
	External []ExternalSymbol
	BindingTargets

	// Derived only on demand during serial graph preparation. The original
	// proof strengths and all returned slices stay immutable.
	constrained, speculative *BindingTargets
}

// BindingTargets separates navigation, declaration and runtime lookup.
type BindingTargets struct {
	Items, Declarations          []BindingTarget
	Types, QueriedValues, Values []BindingTarget
}

// +spec=An unchanged export keeps its import targets across batches. Cap
// confidence once per route strength without weakening the export itself.
// +link=component://docs/resource.md#跨批次复用导入绑定
func (x *Index) ImportTargets(b *ExportBinding, confidence Confidence) *BindingTargets {
	if confidence == Exact {
		return &b.BindingTargets
	}
	slot := &b.constrained
	if confidence == Speculative {
		slot = &b.speculative
	}
	if *slot == nil {
		project := func(in []BindingTarget) []BindingTarget {
			if len(in) == 0 {
				return nil
			}
			if len(in) == 1 {
				target := in[0]
				target.Confidence = target.Confidence.Weaker(confidence)
				if target.Confidence == in[0].Confidence {
					return in
				}
				return []BindingTarget{target}
			}
			out := make([]BindingTarget, len(in))
			for i, t := range in {
				t.Confidence = t.Confidence.Weaker(confidence)
				out[i] = t
			}
			return x.UniqueBindingTargets(out)
		}
		*slot = &BindingTargets{
			Items: project(b.Items), Declarations: project(b.Declarations),
			Types: project(b.Types), QueriedValues: project(b.QueriedValues), Values: project(b.Values),
		}
	}
	return *slot
}

// ExportSolution borrows the last successful pass's immutable rules and
// bindings. Reusing the whole table charges the original proof count.
type ExportSolution struct {
	Rules    []ExportRule
	Bindings ExportTable
	Proofs   int
}

func (g *Graph) AddExport(rule ExportRule, limit int) error {
	if g.Remaining(limit) <= 0 {
		return ErrEvidenceLimit
	}
	g.Preparation.ExportRules = append(g.Preparation.ExportRules, rule)
	g.proofs++
	return nil
}

func (g *Graph) RecordExports(bindings ExportTable, proofs int) {
	g.Index.Exports = bindings
	g.proofs += proofs
}
