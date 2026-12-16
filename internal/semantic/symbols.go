package semantic

// SymbolID identifies a logical symbol inside a snapshot. Its anchor is a
// declaration for navigation, not the complete set of contributing sites.
type SymbolID struct{ Anchor Ref }

// Symbol collects the source declarations of a logical name. Each declaration
// remains an independent navigation endpoint.
type Symbol struct {
	ID           SymbolID
	Declarations []Ref
}

func (x *Index) SymbolOf(r Ref) Symbol {
	if group := x.groups[r]; group != nil {
		return *group
	}
	return Symbol{ID: SymbolID{Anchor: r}, Declarations: []Ref{r}}
}

func (x *Index) declareSymbols(f Facts) {
	for _, group := range f.DeclarationGroups {
		s := &Symbol{}
		for _, i := range group {
			s.Declarations = append(s.Declarations, DeclarationRef(f.Path, i))
		}
		s.ID = SymbolID{Anchor: s.Declarations[0]}
		if x.groups == nil {
			x.groups = make(map[Ref]*Symbol)
		}
		for _, r := range s.Declarations {
			x.groups[r] = s
		}
	}
}
