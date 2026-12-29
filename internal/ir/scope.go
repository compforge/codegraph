package ir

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
	NamespaceSpace // A qualifier in a type path, independent of ordinary type and value names.
	BothSpaces     = TypeSpace | ValueSpace
	AllSpaces      = BothSpaces | NamespaceSpace
)

// In a qualified type, the final name denotes a type but the lexical
// lookup starts with its namespace. Value queries keep value lookup.
func (s BindingSpace) Root(qualifier string) BindingSpace {
	if s == TypeSpace && qualifier != "" {
		return NamespaceSpace
	}
	return s
}

// Binding keeps a name's declaration and hints in its owning lexical scope.
// Target=-1 means a binding exists without a supported graph declaration.
type Binding struct {
	Name, Kind    string
	Scope, Target int
	Space         BindingSpace
	Item          ImportSite // valid for import bindings
	Span
	NameSite Span
	Hints    []CallTarget
	// InitializedAtDeclaration keeps an earlier read in this execution from
	// using the initializer. The declaration remains visible for navigation.
	InitializedAtDeclaration bool
}

func (b Binding) BeforeInitialization(table *SymbolTable, read Span) bool {
	return b.InitializedAtDeclaration && read.Start < b.NameSite.Start &&
		table.executionScope(table.ScopeAt(read)) == table.executionScope(b.Scope)
}

func (l *ScopeLayout) executionScope(scope int) int {
	for ; scope > 0; scope = l.Scopes[scope].Parent {
		if l.Scopes[scope].Kind == "function" {
			return scope
		}
	}
	return 0
}

// ScopeLayout records lexical regions and syntax sites shared by both passes.
type ScopeLayout struct {
	Scopes         []Scope
	syntax         map[Span]bool
	typeParameters map[string][]parameterBinding
	genericOwners  map[Span]bool
	inlineImports  map[Span]ImportSite
}

// ScopeFacts records binding sites in their written scopes. Collection cannot
// look names up in a partial table. Only analysis assigns binding ownership.
// +link=component://docs/compiler/README.md
type ScopeFacts struct {
	ScopeLayout
	Sites []Binding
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
// +link=component://docs/compiler/README.md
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

// HasImport leaves the source item selection to the binding pass.
func HasImport(bindings []Binding) bool {
	for _, b := range bindings {
		if b.Kind == "import" {
			return true
		}
	}
	return false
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
		b.Space = AllSpaces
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
type parameterBinding struct {
	scope     Span
	parameter TypeParameter
}

func (l *ScopeLayout) AddTypeParameter(name string, scope, site Span, param TypeParameter) {
	if l.typeParameters == nil {
		l.typeParameters = map[string][]parameterBinding{}
		l.genericOwners = map[Span]bool{}
	}
	l.genericOwners[param.Owner.Span] = true
	l.typeParameters[name] = append(l.typeParameters[name], parameterBinding{scope, param})
	l.MarkSyntax(site)
}

// Generic reports whether this declaration binds its own type parameters.
func (l *SymbolTable) Generic(name Span) bool { return l != nil && l.genericOwners[name] }

// Parameter resolves shadowing before any type argument is read.
func (l *SymbolTable) Parameter(name string, use Span) (TypeParameter, bool) {
	var found parameterBinding
	for _, b := range l.typeParameters[name] {
		if b.scope.Start > use.Start || use.End > b.scope.End {
			continue
		}
		if found.scope.End == 0 || b.scope.End-b.scope.Start < found.scope.End-found.scope.Start {
			found = b
		}
	}
	return found.parameter, found.scope.End != 0
}

func (l *SymbolTable) TypeParameterAt(name string, use Span) bool {
	_, ok := l.Parameter(name, use)
	return ok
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

// Declared reads only this scope, ignoring redirects and outer bindings.
// Lookup results are read-only. Clip the first match so appending another
// declaration cannot overwrite a neighboring binding in the shared table.
func (l *SymbolTable) Declared(scope int, name string, space BindingSpace) []Binding {
	var result []Binding
	for _, i := range l.names[scope][name] {
		if l.Bindings[i].Space&space == 0 {
			continue
		}
		if result == nil {
			result = l.Bindings[i : i+1 : i+1]
		} else {
			result = append(result, l.Bindings[i])
		}
	}
	return result
}

// FlowVariable resolves the storage shared by local loads, stores and guards.
// Imports and hoisted declarations have no mutable slot in this flow.
func (l *SymbolTable) FlowVariable(name string, use Span) (FlowVariable, bool) {
	bs := l.Lookup(name, use)
	if len(bs) == 1 && (bs[0].Kind == "local" || bs[0].Kind == "parameter") {
		return FlowVariable{Name: name, Scope: bs[0].Scope}, true
	}
	return FlowVariable{}, false
}

func (l *SymbolTable) Lookup(name string, use Span) []Binding {
	return l.LookupIn(name, use, ValueSpace)
}

// +spec=Only bindings in the requested space shadow outer declarations.
// +link=component://docs/compiler/README.md
func (l *SymbolTable) LookupIn(name string, use Span, space BindingSpace) []Binding {
	for scope := l.ScopeAt(use); scope >= 0; {
		if destination, ok := l.redirects[scope][name]; ok {
			scope = destination
			continue
		}
		if bindings := l.Declared(scope, name, space); len(bindings) > 0 {
			return bindings
		}
		scope = l.Scopes[scope].Parent
	}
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

func (l *SymbolTable) HasMultipleBindings(scope int, name string) bool {
	return len(l.names[scope][name]) > 1
}
