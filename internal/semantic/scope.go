package semantic

// Scope describes lexical visibility, independently of Namespace membership.
// Parent is the lookup parent; a language can skip a class scope for methods.
type Scope struct {
	Span
	Parent int
	Kind   string
	// OuterExpression is evaluated in the enclosing environment even though
	// its source range lies inside this scope.
	OuterExpression Span
}

// BindingSpace selects the meaning of a name in both lexical and export lookup.
type BindingSpace uint8

const (
	TypeSpace BindingSpace = 1 << iota
	ValueSpace
	BothSpaces = TypeSpace | ValueSpace
)

// Binding keeps a name's declaration and hints in its owning lexical scope.
// Target=-1 means a binding exists without a supported graph declaration.
type Binding struct {
	Name, Kind    string
	Scope, Target int
	Space         BindingSpace
	Sequential    bool       // all stores to this name execute in order within the scope
	Item          ImportSite // valid for import bindings
	Span
	NameSite Span
	Hints    []CallTarget
	// ReplacedAt is the end of the next definite store, or zero when
	// this binding can still reach scope exit.
	ReplacedAt int
}

// ScopeLayout records lexical regions and syntax sites shared by both passes.
type ScopeLayout struct {
	Scopes         []Scope
	syntax         map[Span]bool
	typeParameters map[string][]Span
	inlineImports  map[Span]ImportSite
}

// ScopeFacts records binding sites in their written scopes. Collection cannot
// look names up in a partial table. Only analysis assigns binding ownership.
// +link=component://docs/compiler.md
type ScopeFacts struct {
	ScopeLayout
	Sites []Binding
	// DirectStores marks statements the dialect can order in their owning
	// scope. Nested control flow does not establish a definite overwrite.
	DirectStores map[Span]bool
}

func NewScopeFacts(size int) *ScopeFacts {
	return &ScopeFacts{ScopeLayout: ScopeLayout{
		Scopes: []Scope{{Span: Span{End: size}, Parent: -1, Kind: "module"}},
		syntax: map[Span]bool{},
	}}
}

func (f *ScopeFacts) Add(b Binding) { f.Sites = append(f.Sites, b) }

// SymbolTable is detached, immutable after extraction, and shared by every use pass.
// +spec=Bindings without declaration targets still shadow outer names; snapshot binding results never enter this table.
// +link=component://docs/compiler.md
type SymbolTable struct {
	ScopeLayout
	Bindings  []Binding
	names     map[int]map[string][]int
	redirects map[int]map[string]int
}

// BeginAnalysis transfers the single-file layout to the table. The dialect
// can now set lookup parents and install bindings from the complete site list.
func (f *ScopeFacts) BeginAnalysis() *SymbolTable {
	return &SymbolTable{
		ScopeLayout: f.ScopeLayout,
		names:       map[int]map[string][]int{},
		Bindings:    make([]Binding, 0, len(f.Sites)),
	}
}

// ImportSite identifies a single producer item within a file. Distinct
// specifiers can share a statement span, and scoped imports can share a name.
type ImportSite struct {
	Import, Binding int
}

// Inline imports bind a single source token, independently of lexical names.
func (l *ScopeLayout) AddInlineImport(site Span, imp, binding int) {
	if l.inlineImports == nil {
		l.inlineImports = make(map[Span]ImportSite)
	}
	l.inlineImports[site] = ImportSite{imp, binding}
}

func (l *SymbolTable) InlineImport(site Span) (ImportSite, bool) {
	if l == nil {
		return ImportSite{}, false
	}
	item, ok := l.inlineImports[site]
	return item, ok
}

func (l *ScopeFacts) AddScope(span Span, parent int, kind string) int {
	l.Scopes = append(l.Scopes, Scope{Span: span, Parent: parent, Kind: kind})
	return len(l.Scopes) - 1
}
func (l *SymbolTable) Add(b Binding) {
	if b.Space == 0 {
		b.Space = BothSpaces
	}
	if l.names[b.Scope] == nil {
		l.names[b.Scope] = map[string][]int{}
	}
	for _, i := range l.names[b.Scope][b.Name] {
		old := l.Bindings[i]
		if old.Span == b.Span && old.NameSite == b.NameSite && old.Item == b.Item {
			return
		}
	}
	l.names[b.Scope][b.Name] = append(l.names[b.Scope][b.Name], len(l.Bindings))
	l.Bindings = append(l.Bindings, b)
	l.MarkSyntax(b.NameSite)
}
func (l *ScopeLayout) MarkSyntax(span Span)    { l.syntax[span] = true }
func (l *SymbolTable) IsSyntax(span Span) bool { return l.syntax[span] }
func (l *ScopeLayout) ScopeAt(span Span) int {
	best := 0
	for i, s := range l.Scopes {
		if outer := s.OuterExpression; outer.End > 0 && outer.Start <= span.Start && span.End <= outer.End {
			continue
		}
		b := l.Scopes[best]
		if s.Start <= span.Start && s.End >= span.End && s.End-s.Start <= b.End-b.Start {
			best = i
		}
	}
	return best
}

// Type parameters shadow types only. They do not hide a callable or a
// variable with the same spelling in the value namespace.
func (l *ScopeLayout) AddTypeParameter(name string, scope, site Span) {
	if l.typeParameters == nil {
		l.typeParameters = map[string][]Span{}
	}
	l.typeParameters[name] = append(l.typeParameters[name], scope)
	l.MarkSyntax(site)
}
func (l *SymbolTable) TypeParameterAt(name string, use Span) bool {
	for _, scope := range l.typeParameters[name] {
		if scope.Start <= use.Start && use.End <= scope.End {
			return true
		}
	}
	return false
}

// Redirect routes lookup to an enclosing scope. A negative destination
// blocks fallback when a directive has no valid enclosing binding.
func (l *SymbolTable) Redirect(scope int, name string, destination int) {
	if l.redirects == nil {
		l.redirects = make(map[int]map[string]int)
	}
	if l.redirects[scope] == nil {
		l.redirects[scope] = make(map[string]int)
	}
	l.redirects[scope][name] = destination
}

// AnalyzeSequentialStores records overwrites only when every binding of
// the name participates in one ordered sequence in its own scope.
// +link=component://docs/compiler.md
func (l *SymbolTable) AnalyzeSequentialStores(direct map[Span]bool) {
	for scope, names := range l.names {
		for name, ids := range names {
			if _, redirected := l.redirects[scope][name]; redirected {
				continue
			}
			if !l.sequential(ids, direct) {
				continue
			}
			for i, id := range ids {
				l.Bindings[id].Sequential = true
				if i+1 < len(ids) {
					l.Bindings[id].ReplacedAt = l.Bindings[ids[i+1]].End
				}
			}
		}
	}
}

func (l *SymbolTable) sequential(ids []int, direct map[Span]bool) bool {
	prev := l.Bindings[ids[0]]
	if !direct[prev.Span] {
		return false
	}
	for _, id := range ids[1:] {
		b := l.Bindings[id]
		if !direct[b.Span] || b.Space != prev.Space || b.Start < prev.End {
			return false
		}
		prev = b
	}
	return true
}

// Declared reads only this scope, ignoring redirects and outer bindings.
func (l *SymbolTable) Declared(scope int, name string, space BindingSpace) []Binding {
	ids := l.names[scope][name]
	if len(ids) == 0 {
		return nil
	}
	result := make([]Binding, 0, len(ids))
	for _, i := range ids {
		if b := l.Bindings[i]; b.Space&space != 0 {
			result = append(result, b)
		}
	}
	return result
}

func (l *SymbolTable) Lookup(name string, use Span) []Binding {
	return l.LookupIn(name, use, ValueSpace)
}

// +spec=Only bindings in the requested space shadow outer declarations.
// +link=component://docs/compiler.md
func (l *SymbolTable) LookupIn(name string, use Span, space BindingSpace) []Binding {
	origin := l.ScopeAt(use)
	for scope := origin; scope >= 0; {
		if destination, ok := l.redirects[scope][name]; ok {
			scope = destination
			continue
		}
		if bindings := l.Declared(scope, name, space); len(bindings) > 0 {
			return reachingBindings(bindings, origin, use)
		}
		scope = l.Scopes[scope].Parent
	}
	return nil
}

func reachingBindings(bindings []Binding, origin int, use Span) []Binding {
	if !bindings[0].Sequential {
		return bindings
	}
	// A nested callable may run after a later store. Its source position
	// alone cannot select an intermediate value.
	if origin != bindings[0].Scope && use.Start < bindings[len(bindings)-1].End {
		return bindings
	}
	for i, b := range bindings {
		if b.End <= use.Start && (b.ReplacedAt == 0 || use.Start < b.ReplacedAt) {
			return bindings[i : i+1]
		}
	}
	// The local name shadows outer bindings before its first store.
	return nil
}

// ImportAt follows the same lookup parents and redirects as a local declaration.
func (l *SymbolTable) ImportAt(name string, use Span, space BindingSpace) (ImportSite, bool) {
	if item, ok := l.InlineImport(use); ok {
		return item, true
	}
	if l != nil {
		visible := l.LookupIn(name, use, space)
		if len(visible) == 1 && visible[0].Kind == "import" {
			return visible[0].Item, true
		}
	}
	return ImportSite{}, false
}
