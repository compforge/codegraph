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
	match := f.lookupReference(r)
	return match.Target, match.State
}

// LexicalMatch accompanies a candidate during binding. Bindings borrows the
// scope's declarations before reaching definitions select the visible writes.
// A syntax-specific constraint can decide State without a table lookup.
type LexicalMatch struct {
	Target   int
	State    MatchState
	Bindings []Binding
}

func (f Facts) lookupReference(r Reference) LexicalMatch {
	match := LexicalMatch{Target: -1}
	if _, ok := f.Lexical.InlineImport(r.Span); ok {
		return match
	}
	if target, ok := f.localNames[r.Span]; ok {
		if target < 0 {
			match.State = Shadowed
		} else {
			match.Target, match.State = target, Bound
		}
		return match
	}
	if f.Lexical == nil || r.Receiver != "" || r.Member {
		return match
	}
	if r.Space() == TypeSpace && f.Lexical.TypeParameterAt(r.Name, r.Span) {
		match.State = Shadowed
		return match
	}
	match.Bindings = f.Lexical.LookupIn(r.Name, r.Span, r.Space())
	if len(match.Bindings) == 0 || HasImport(match.Bindings) {
		return match
	}
	for _, b := range match.Bindings {
		if b.Target < 0 {
			match.State = Shadowed
			return match
		}
	}
	if len(match.Bindings) > 1 {
		match.State = Candidates
	} else {
		match.Target, match.State = match.Bindings[0].Target, Bound
	}
	return match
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

func (x *Result) TargetState(targets []BindingTarget) MatchState {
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
