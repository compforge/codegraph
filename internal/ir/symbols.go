package ir

import "fmt"

// SymbolID identifies a logical symbol inside a snapshot. Its anchor is a
// declaration for navigation, not the complete set of contributing sites.
type SymbolID struct{ Anchor Ref }

// Symbol collects the source declarations of a logical name. Each declaration
// remains an independent navigation endpoint.
type Symbol struct {
	ID           SymbolID
	Declarations []Ref
}

func (x *Result) SymbolOf(r Ref) Symbol {
	return symbolOf(x.groups, r)
}

func symbolOf(groups map[Ref]*Symbol, r Ref) Symbol {
	if group := groups[r]; group != nil {
		return *group
	}
	return Symbol{ID: SymbolID{Anchor: r}, Declarations: []Ref{r}}
}

// IsOverloadSignature distinguishes a navigable signature from its callable
// group's implementation, which is the only dispatch target.
// +link=component://docs/ir/README.md#声明与符号身份
func (x *Result) IsOverloadSignature(r Ref) bool {
	group := x.groups[r]
	if group == nil || group.ID.Anchor == r {
		return false
	}
	kind := x.Files[r.Path].Declarations[r.Declaration].Kind
	return kind == "method" || kind == "function"
}

// +spec=Only declarations grouped by the frontend share a target. Keep the
// original Ref for navigation, evidence, and independently named source items.
// +link=component://docs/ir/README.md#声明与符号身份
func (x *Result) sameTarget(a, b Ref) bool {
	return a == b || x.SymbolOf(a).ID == x.SymbolOf(b).ID
}

func (x *Result) declareSymbols(f Facts) error {
	for n, group := range f.DeclarationGroups {
		if len(group) < 2 {
			return fmt.Errorf("%s: declaration group %d has %d members", f.Path, n, len(group))
		}
		if x.groups == nil {
			x.groups = make(map[Ref]*Symbol)
		}
		s := &Symbol{ID: SymbolID{Anchor: DeclarationRef(f.Path, group[0])}, Declarations: make([]Ref, len(group))}
		for j, i := range group {
			r := DeclarationRef(f.Path, i)
			if i < 0 || i >= len(f.Declarations) {
				return fmt.Errorf("%s: declaration group %d has invalid ordinal %d", f.Path, n, i)
			}
			if x.groups[r] != nil {
				return fmt.Errorf("%s: declaration group %d repeats ordinal %d", f.Path, n, i)
			}
			s.Declarations[j], x.groups[r] = r, s
		}
	}
	return nil
}
