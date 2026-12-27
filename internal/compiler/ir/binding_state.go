package ir

import "github.com/compforge/codegraph/pkg"

// MatchState separates a missing rule from a proven shadow that forbids fallback.
type MatchState uint8

const (
	NotApplicable MatchState = iota
	Unresolved
	Bound
	Candidates
	Shadowed
)

// RecordLocal records syntax-specific lexical constraints (Go object identity,
// explicit namespace access or blocked fallback) outside the source occurrence.
// A negative declaration denotes a name hidden from outer lookup.
func (f *Facts) RecordLocal(at Span, declaration int) {
	if f.localNames == nil {
		f.localNames = make(map[Span]int)
	}
	f.localNames[at] = declaration
}

// Local resolves ordinary names from the final lexical table. No cross-file
// result is cached in document facts, even when expanding a local build.
func (f Facts) Local(r Reference) (int, MatchState) {
	if _, ok := f.Lexical.InlineImport(r.Span); ok {
		return -1, NotApplicable
	}
	if target, ok := f.localNames[r.Span]; ok {
		if target < 0 {
			return -1, Shadowed
		}
		return target, Bound
	}
	if f.Lexical == nil {
		return -1, NotApplicable
	}
	if !r.Member && r.Receiver == "" && r.Space() == TypeSpace && f.Lexical.TypeParameterAt(r.Name, r.Span) {
		return -1, Shadowed
	}
	if r.Receiver != "" || r.Member {
		return -1, NotApplicable
	}
	bs := f.Lexical.LookupIn(r.Name, r.Span, r.Space())
	if len(bs) == 0 || HasImport(bs) {
		return -1, NotApplicable
	}
	for _, b := range bs {
		if b.Target < 0 {
			return -1, Shadowed
		}
	}
	if len(bs) > 1 {
		return -1, Candidates
	}
	return bs[0].Target, Bound
}

// typeof occurs in a type expression but queries the value declaration.
func (r Reference) Space() BindingSpace {
	if r.TypeQualifier {
		return NamespaceSpace
	}
	if r.Kind == pkg.UsesType && !r.TypeQuery {
		return TypeSpace
	}
	return ValueSpace
}

func (x *Index) TargetState(targets []BindingTarget) MatchState {
	if len(targets) == 0 {
		return Unresolved
	}
	if x.ambiguous(targets) {
		return Candidates
	}
	for _, target := range targets {
		if target.Confidence != Exact {
			return Candidates
		}
	}
	return Bound
}
