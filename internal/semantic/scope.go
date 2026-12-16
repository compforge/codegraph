package semantic

// Scope describes lexical visibility, independently of Namespace membership.
// Parent is the lookup parent; a language can skip a class scope for methods.
type Scope struct {
	Span
	Parent int
	Kind   string
}

// Binding keeps a name's declaration and hints in its owning lexical scope.
// Target=-1 means a binding exists without a supported graph declaration.
type Binding struct {
	Name, Kind    string
	Scope, Target int
	Span
	NameSite Span
	Hints    []CallTarget
}

// SymbolTable is detached, immutable after extraction, and shared by every use pass.
// +spec=Bindings without declaration targets still shadow outer names; snapshot binding results never enter this table.
// +link=component://docs/compiler.md
type SymbolTable struct {
	Scopes         []Scope
	Bindings       []Binding
	names          map[int]map[string][]int
	syntax         map[Span]bool
	redirects      map[int]map[string]int
	typeParameters map[string][]Span
	inlineImports  map[Span]importItemIndex
}

func NewSymbolTable(size int) *SymbolTable {
	return &SymbolTable{Scopes: []Scope{{Span: Span{End: size}, Parent: -1, Kind: "module"}}, names: map[int]map[string][]int{}, syntax: map[Span]bool{}}
}

type importItemIndex struct {
	Import, Binding int
}

// Inline imports bind a single source token, independently of lexical names.
func (l *SymbolTable) AddInlineImport(site Span, imp, binding int) {
	if l.inlineImports == nil {
		l.inlineImports = make(map[Span]importItemIndex)
	}
	l.inlineImports[site] = importItemIndex{imp, binding}
}

func (l *SymbolTable) InlineImport(site Span) (importItemIndex, bool) {
	if l == nil {
		return importItemIndex{}, false
	}
	item, ok := l.inlineImports[site]
	return item, ok
}

func (l *SymbolTable) AddScope(span Span, parent int, kind string) int {
	l.Scopes = append(l.Scopes, Scope{span, parent, kind})
	return len(l.Scopes) - 1
}
func (l *SymbolTable) Add(b Binding) {
	if l.names[b.Scope] == nil {
		l.names[b.Scope] = map[string][]int{}
	}
	for _, i := range l.names[b.Scope][b.Name] {
		old := l.Bindings[i]
		if old.Span == b.Span && old.NameSite == b.NameSite {
			return
		}
	}
	l.names[b.Scope][b.Name] = append(l.names[b.Scope][b.Name], len(l.Bindings))
	l.Bindings = append(l.Bindings, b)
	l.MarkSyntax(b.NameSite)
}
func (l *SymbolTable) MarkSyntax(span Span)    { l.syntax[span] = true }
func (l *SymbolTable) IsSyntax(span Span) bool { return l.syntax[span] }
func (l *SymbolTable) ScopeAt(span Span) int {
	best := 0
	for i, s := range l.Scopes {
		b := l.Scopes[best]
		if s.Start <= span.Start && s.End >= span.End && s.End-s.Start <= b.End-b.Start {
			best = i
		}
	}
	return best
}

// Type parameters shadow types only. They do not hide a callable or a
// variable with the same spelling in the value namespace.
func (l *SymbolTable) AddTypeParameter(name string, scope, site Span) {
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

func (l *SymbolTable) Lookup(name string, use Span) []Binding {
	for scope := l.ScopeAt(use); scope >= 0; {
		if destination, ok := l.redirects[scope][name]; ok {
			scope = destination
			continue
		}
		ids := l.names[scope][name]
		if len(ids) == 0 {
			scope = l.Scopes[scope].Parent
			continue
		}
		result := make([]Binding, 0, len(ids))
		for _, i := range ids {
			result = append(result, l.Bindings[i])
		}
		return result
	}
	return nil
}
