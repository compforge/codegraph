package ir

import (
	"context"
	"fmt"
)

// CheckedCallInputs records checker observations that cannot be recovered from
// names and selections alone.
// +spec=Build targets, argument bindings and dispatch indexes only when
// the compilation consumes these inputs.
// +link=component://docs/compiler/analysis.md#接口实参分派
type CheckedCallInputs struct {
	Applications   map[SourceLocation]CheckedApplication
	MethodScopes   map[string]int // Index into ScopeFiles for each document admitting speculative lookup.
	ScopeFiles     [][]string     // Shared by all documents in the same package view.
	LiteralTypes   map[SourceLocation]Ref
	CallableFields map[SourceLocation]Ref
	MethodSets     [][]MethodImplementation
	Truncated      bool // The retained prefix alone exceeds the evidence allowance.
}

type CheckedApplication struct {
	Disallowed, Rejected bool // Operand cannot name a body vs. arguments contradict its signature.
	Builtin, UnknownType bool
	InTest               bool
	Selectors            []CheckedSelector
	Slots                []InterfaceSlot
	Receivers            []InterfaceReceiver
}

type CheckedSelector struct {
	At       Span
	Fallback string // Only untyped variables permit lookup by spelling.
}

// InterfaceSlot describes assignability, independently of which function
// will be invoked. Distinct instances can share identical declaration pairs.
type InterfaceSlot struct {
	Slot, MethodSet                      int
	ParameterType, ArgumentType          Ref
	ParameterInstance, OpenParameterType DispatchTypeID
	ParameterOrigin                      ParameterOrigin
}

func (in *CheckedCallInputs) Validate(ctx context.Context, g *Graph) error {
	x := g.Index
	decl := func(r Ref) bool { return r.IsDeclaration() && x.validRef(r) }
	for _, plan := range g.Resolution.Inputs.Plans {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(plan.Operations) == 0 || plan.Operations[0] != ResolveChecked {
			continue
		}
		for _, path := range plan.Paths {
			for i, site := range g.Calls[path] {
				if err := ctx.Err(); err != nil {
					return err
				}
				if site.Ordinal < 0 || site.Ordinal >= len(x.Files[path].Calls) {
					return fmt.Errorf("%s: invalid call ordinal %d at site %d", path, site.Ordinal, i)
				}
				if site.Excluded {
					continue
				}
				call := x.Files[path].Calls[site.Ordinal]
				at := SourceLocation{Path: path, Span: call.Span}
				if _, ok := in.Applications[at]; !ok {
					return fmt.Errorf("missing checked application at %v", at)
				}
			}
		}
	}
	for i, set := range in.MethodSets {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, pair := range set {
			if !decl(pair.Requirement) || !decl(pair.Implementation) {
				return fmt.Errorf("invalid method declaration in set %d", i)
			}
		}
	}
	for at, app := range in.Applications {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !x.validLocation(&at) {
			return fmt.Errorf("invalid application at %v", at)
		}
		for _, selector := range app.Selectors {
			if _, ok := in.MethodScopes[at.Path]; selector.Fallback != "" && !ok {
				return fmt.Errorf("missing method scope at %v", at)
			}
			if !inSource(selector.At, x.Files[at.Path].Source) {
				return fmt.Errorf("invalid selector at %v", at)
			}
		}
		last := -1
		for _, slot := range app.Slots {
			if slot.Slot <= last || slot.MethodSet < 0 || slot.MethodSet >= len(in.MethodSets) ||
				!decl(slot.ParameterType) || !decl(slot.ArgumentType) || slot.ParameterInstance == 0 {
				return fmt.Errorf("invalid interface slot %d at %v", slot.Slot, at)
			}
			last = slot.Slot
		}
	}
	for _, refs := range []map[SourceLocation]Ref{in.LiteralTypes, in.CallableFields} {
		if err := ctx.Err(); err != nil {
			return err
		}
		for at, r := range refs {
			if !x.validLocation(&at) || !decl(r) {
				return fmt.Errorf("invalid field or literal type at %v", at)
			}
		}
	}
	for path, scope := range in.MethodScopes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, ok := x.Files[path]; !ok || scope < 0 || scope >= len(in.ScopeFiles) {
			return fmt.Errorf("%s: invalid method scope %d", path, scope)
		}
	}
	for scope, paths := range in.ScopeFiles {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, p := range paths {
			if _, ok := x.Files[p]; !ok {
				return fmt.Errorf("method scope %d: unknown document %q", scope, p)
			}
		}
	}
	return nil
}

func (g *Graph) DirectField(at SourceLocation) (Ref, bool) {
	members := g.Selections[at].Members
	if len(members) != 1 || members[0].Inherited || !members[0].Ref.IsDeclaration() {
		return Ref{}, false
	}
	ref := members[0].Ref
	decl := g.Scope.Files[ref.Path].Declarations[ref.Declaration]
	return ref, decl.Kind == "field" && decl.Parent >= 0
}
