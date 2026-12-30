package ir

// ArgumentIndex stores each direct call once for all parameters of its
// declaration. A temporary write analysis can build a separate index.
// +link=component://docs/compiler/analysis.md#跨函数值流
type ArgumentIndex struct {
	callers    map[Ref]*directCallers
	parameters map[SourceLocation]ArgumentSources
}

type directCallers struct {
	callee Ref
	sites  []SourceLocation
	slots  int // Number of attributable parameters, excluding anonymous slots.
}

// ArgumentSources borrows the caller list for one parameter entry.
type ArgumentSources struct {
	callers *directCallers
	slot    int
}

func (a ArgumentSources) Len() int {
	if a.callers == nil {
		return 0
	}
	return len(a.callers.sites)
}

func (a ArgumentSources) At(i int) ArgumentBinding {
	return ArgumentBinding{Site: a.callers.sites[i], Callee: a.callers.callee, Slot: a.slot}
}

func (x *ArgumentIndex) Empty() bool { return len(x.parameters) == 0 }

func (x *ArgumentIndex) Lookup(entry SourceLocation) ArgumentSources {
	return x.parameters[entry]
}

// Add records one observed site, including a call with missing actuals.
// The declaration's parameter positions are fixed for this compilation.
func (x *ArgumentIndex) Add(callee Ref, site SourceLocation, params []Span) {
	if len(params) == 0 {
		return
	}
	if group := x.callers[callee]; group != nil {
		group.sites = append(group.sites, site)
		return
	}
	if x.callers == nil {
		x.callers = make(map[Ref]*directCallers)
		x.parameters = make(map[SourceLocation]ArgumentSources)
	}
	group := &directCallers{callee: callee}
	for slot, param := range params {
		if param.End == 0 {
			continue
		}
		group.slots++
		entry := SourceLocation{Path: callee.Path, Span: param}
		x.parameters[entry] = ArgumentSources{callers: group, slot: slot}
	}
	if group.slots != 0 {
		group.sites = []SourceLocation{site}
		x.callers[callee] = group
	}
}

// +spec=Charge each attributable slot even though all slots share a single
// call. An exhausted evidence budget cannot publish part of a call.
// +link=component://docs/compiler/analysis.md#跨函数值流
func (g *Graph) BindArguments(callee Ref, site SourceLocation, params []Span, limit int) error {
	if len(params) == 0 {
		return nil
	}
	cost := 0
	if group := g.Resolution.Arguments.callers[callee]; group != nil {
		cost = group.slots
	} else {
		for _, param := range params {
			if param.End != 0 {
				cost++
			}
		}
	}
	if cost > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	g.Resolution.Arguments.Add(callee, site, params)
	g.proofs += cost
	return nil
}
