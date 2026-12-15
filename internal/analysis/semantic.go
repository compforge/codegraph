package analysis

import (
	"context"

	"github.com/compforge/codegraph/pkg"
)

// SemanticModel owns a single analysis snapshot. Only the derived index is
// needed for graph selection. Source facts can outlive the model.
// +spec=Bindings and inferred types belong to one build, including failed lookups.
// +link=component://docs/build.md
type SemanticModel struct {
	Index    *Index
	Types    TypeFlow
	Bindings []ReferenceBinding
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
	Basis, Reason string
	State         MatchState
}

// Resolution collects one language's type and name proofs before lowering.
// The same bound applies to expansion of reference and call evidence.
type Resolution struct {
	Types    *TypeFlow
	Bindings []ReferenceBinding
	proofs   int
}

func (out *Resolution) Remaining(limit int) int { return limit - out.proofs }
func (out *Resolution) Bind(path string, ordinal int, b ReferenceBinding, limit int) error {
	if len(b.Targets) > out.Remaining(limit) {
		return ErrEdgeLimit
	}
	b.Path, b.Reference = path, ordinal
	b.State = TargetState(b.Targets)
	if b.State != Unresolved {
		b.Reason = ""
	}
	out.Bindings = append(out.Bindings, b)
	out.proofs += len(b.Targets)
	return nil
}

// Derive runs after call binding so the callee and a name read are not
// counted twice. Only this stage turns a reference proof into dependencies.
func (m *SemanticModel) Derive(ctx context.Context, result Resolution) ([]Gap, error) {
	var gaps []Gap
	base := len(m.Bindings)
	if base == 0 {
		m.Bindings = result.Bindings
	} else {
		m.Bindings = append(m.Bindings, result.Bindings...)
	}
	for i := base; i < len(m.Bindings); i++ {
		b := &m.Bindings[i]
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := m.Index.Files[b.Path].References[b.Reference]
		if b.Operation == "" {
			b.Operation = r.UseKind()
		}
		if b.State == Unresolved {
			gaps = append(gaps, Gap{Path: b.Path, Code: "unresolved_reference", Reference: r.Name, Relation: string(r.UseKind()), Span: r.Span, Reason: b.Reason})
			continue
		}
		for _, t := range b.Targets {
			m.Index.Lower(Edge{Source: SourceRef(b.Path, r.Owner), Target: t.Ref, Kind: b.Operation, Confidence: t.Confidence, Basis: b.Basis, Path: b.Path, Span: r.Span})
			if err := m.Index.Err(); err != nil {
				return nil, err
			}
		}
	}
	return gaps, nil
}
