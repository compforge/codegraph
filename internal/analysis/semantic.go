package analysis

import "github.com/compforge/codegraph/pkg"

// SemanticGraph is the working IR for one build. Binding, classification and
// dispatch add facts to it before projection creates the public graph.
// +spec=Only detached file facts survive a rebuild. No partial graph is published.
// +link=component://docs/build.md
type SemanticGraph struct {
	Scope      BuildScope
	Index      *Index
	Hierarchy  *TypeHierarchy
	Types      *TypeFlow
	Bindings   []ReferenceBinding
	Calls      map[string][]CallSite
	Arguments  []ArgumentBinding
	Operations map[string][]Operation
	Gaps       []Gap
	proofs     int
	callees    map[SourceLocation]int
}

func NewSemanticGraph(scope BuildScope, limits Limits) *SemanticGraph {
	index := NewBoundedIndex(scope.Files, limits)
	index.Resolution = scope.Resolution
	types := NewTypeFlow(limits.TypeSteps)
	return &SemanticGraph{Scope: scope, Index: index, Types: &types, Calls: make(map[string][]CallSite), Operations: make(map[string][]Operation)}
}

// RecordRelations installs a language pass's structural facts in the shared index.
func (g *SemanticGraph) RecordRelations(edges []Edge, gaps []Gap, err error) error {
	if err != nil {
		return err
	}
	for _, edge := range edges {
		g.Index.Add(edge)
		if err := g.Index.Err(); err != nil {
			return err
		}
	}
	g.Gaps = append(g.Gaps, gaps...)
	return nil
}

// ArgumentBinding records observed concrete input to an interface slot.
// Dispatch can use this evidence without reinterpreting call syntax.
type ArgumentBinding struct {
	Site                        SourceLocation
	Callee                      Ref
	Slot                        int
	ParameterType, ArgumentType Ref
}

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

// ReferenceBinding identifies an occurrence by document and ordinal. A
// failed proof retains the occurrence and reason without inventing a target.
type ReferenceBinding struct {
	Path          string
	Reference     int
	Operation     pkg.RelationKind
	Targets       []BindingTarget
	Members       []MethodTarget // Preserve inherited lookup evidence for dispatch.
	Basis, Reason string
	State         MatchState
}

func (out *SemanticGraph) Remaining(limit int) int { return limit - out.proofs }

func (out *SemanticGraph) Bind(f Facts, ordinal int, b ReferenceBinding, limit int) error {
	if len(b.Targets) > out.Remaining(limit) {
		return ErrEdgeLimit
	}
	b.Path, b.Reference = f.Path, ordinal
	r := f.References[ordinal]
	if b.Operation == "" {
		b.Operation = r.UseKind()
	}
	if r.UseKind() == CallTargetUse {
		if out.callees == nil {
			out.callees = map[SourceLocation]int{}
		}
		out.callees[SourceLocation{Path: f.Path, Span: r.Span}] = len(out.Bindings)
	}
	b.State = TargetState(b.Targets)
	if b.State != Unresolved {
		b.Reason = ""
	}
	out.Bindings = append(out.Bindings, b)
	out.proofs += len(b.Targets)
	return nil
}
