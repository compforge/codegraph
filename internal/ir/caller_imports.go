package ir

// CallerDemand separates the declaration spelling from the names under
// which a module exposes it. No proven exports means a module-wide search.
type CallerDemand struct {
	Name    string
	Exports []string
}

// HasStaticBindings reports whether named module bindings are available.
// Unsupported declaration shapes can coexist with complete import syntax.
func (f Facts) HasStaticBindings() bool {
	if f.Lexical == nil {
		return false
	}
	for _, issue := range f.Issues {
		if issue.Code != "unsupported_declaration" {
			return false
		}
	}
	return true
}

// NonCallUses reports names that may escape through something other than
// a direct call. A reference without a unique call token stays conservative.
func (f Facts) NonCallUses() map[string]bool {
	direct := make([]bool, len(f.References))
	for _, c := range f.Calls {
		if c.CalleeReference > 0 && c.Receiver == "" && !c.ComputedReceiver {
			direct[c.CalleeReference-1] = true
		}
	}
	values := map[string]bool{}
	for i, r := range f.References {
		if !direct[i] {
			values[r.Name] = true
		}
	}
	return values
}
