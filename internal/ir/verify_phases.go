package ir

import (
	"context"
	"fmt"
)

// +spec=Call resolution consumes the same detached operands on a direct
// compilation and after checkpoint restoration.
// +link=component://docs/compiler/pipeline.md#阶段验证与调试
func (g *Graph) VerifyCallInputs(ctx context.Context) error {
	if err := g.Resolution.Inputs.Checked.Validate(ctx, g); err != nil {
		return err
	}
	return g.Resolution.Inputs.Modules.Validate(ctx, g)
}

func (g *Graph) VerifyDeclarations(ctx context.Context) error {
	if err := g.Verify(ctx); err != nil {
		return err
	}
	for path, f := range g.Index.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, ok := g.Index.Nodes[DocumentRef(path)]; !ok {
			return fmt.Errorf("%s: missing document", path)
		}
		for i, d := range f.Declarations {
			if _, ok := g.Index.Nodes[DeclarationRef(path, i)]; !ok || d.Parent < -1 || d.Parent >= len(f.Declarations) || d.Parent == i {
				return fmt.Errorf("%s: invalid declaration %d with parent %d", path, i, d.Parent)
			}
		}
	}
	return nil
}

func (g *Graph) verifyNames(ctx context.Context) error {
	x := g.Index
	for site, b := range g.Resolution.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !x.validLocation(&site) || b.ValueSite != (SourceLocation{}) && !x.validLocation(&b.ValueSite) || !x.validOperands(b.Targets) {
			return fmt.Errorf("invalid name operand at %v", site)
		}
	}
	for site, b := range g.Resolution.Callables {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !x.validLocation(&site) || len(b.Targets) == 0 || !x.validOperands(b.Targets) {
			return fmt.Errorf("invalid callable operand at %v", site)
		}
	}
	return ctx.Err()
}

func (x *Index) verifySelection(s Selection) error {
	if a := s.Receiver.Symbol.Anchor; a != (Ref{}) && !x.validRef(a) {
		return fmt.Errorf("invalid receiver %v", a)
	}
	if p := s.Property; p != nil && (!x.validLocation(&p.SourceLocation) || !inSource(p.Key, x.Files[p.Path].Source)) {
		return fmt.Errorf("invalid property %v", p)
	}
	for _, m := range s.Members {
		if _, ok := x.Nodes[m.Ref]; !ok || !m.IsDeclaration() || !m.Confidence.Valid() {
			return fmt.Errorf("invalid member %v", m.Ref)
		}
	}
	return nil
}

func (g *Graph) VerifyBindings(ctx context.Context) error {
	if err := g.verifyNames(ctx); err != nil {
		return err
	}
	if err := g.verifyReferences(ctx); err != nil {
		return err
	}
	if err := g.Index.verifySelections(ctx, g.Selections, false); err != nil {
		return err
	}
	return g.Index.verifySelections(ctx, g.Preparation.PropertyReferences, true)
}

func (x *Index) verifySelections(ctx context.Context, table map[SourceLocation]Selection, declarationOnly bool) error {
	for at, selection := range table {
		if !x.validLocation(&at) {
			return fmt.Errorf("invalid selection site %v", at)
		}
		if err := x.verifySelectionTree(ctx, selection, declarationOnly); err != nil {
			return fmt.Errorf("selection at %v: %w", at, err)
		}
	}
	return ctx.Err()
}

// +spec=Declaration references require a source target. Dispatch may have
// a known empty selection, but cannot claim a checked operand without evidence.
// +link=component://docs/compiler/pipeline.md#阶段验证与调试
func (x *Index) verifySelectionTree(ctx context.Context, s Selection, declarationOnly bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if declarationOnly && (!s.Known || s.ProjectedOperand || s.Property == nil && len(s.Members) == 0 && len(s.Parts) == 0) {
		return fmt.Errorf("invalid declaration-only selection")
	}
	if s.ProjectedOperand && (!s.Known || !s.HasResult()) {
		return fmt.Errorf("projected selection without a known result")
	}
	if err := x.verifySelection(s); err != nil {
		return err
	}
	for _, part := range s.Parts {
		if err := x.verifySelectionTree(ctx, part, declarationOnly); err != nil {
			return err
		}
	}
	return nil
}

func (g *Graph) VerifyDiscovery(ctx context.Context) error {
	for path, f := range g.Scope.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		in := g.Discovery[path]
		if in == nil || len(in.References) != len(f.References) {
			return fmt.Errorf("%s: incomplete discovery inputs", path)
		}
		for _, i := range in.BindingIndices {
			if i < 0 || i >= len(g.Bindings) || g.Bindings[i].Path != path {
				return fmt.Errorf("%s: invalid discovery binding %d", path, i)
			}
		}
	}
	return nil
}

func (g *Graph) VerifyCalls(ctx context.Context) error {
	x := g.Index
	sites := make(map[SourceLocation]*CallSite)
	for path, calls := range g.Calls {
		f, ok := x.Files[path]
		last := -1
		for i := range calls {
			if err := ctx.Err(); err != nil {
				return err
			}
			c := &calls[i]
			if !ok || c.Ordinal <= last || c.Ordinal >= len(f.Calls) || c.Owner < -1 || c.Owner >= len(f.Declarations) {
				return fmt.Errorf("%s: invalid call site %d", path, i)
			}
			last = c.Ordinal
			at := SourceLocation{path, f.Calls[c.Ordinal].Span}
			sites[at] = c
			for _, b := range c.Targets {
				if _, ok := x.Nodes[b.Target]; !ok || !b.Confidence.Valid() || b.Roles&RoleCall == 0 || !x.validLocation(b.Location) {
					return fmt.Errorf("invalid call target %v at %v", b.Target, at)
				}
			}
		}
	}
	// Missing actuals are legal. Only the formal slot and the call that
	// selected its declaration are required to exist.
	for entry, args := range g.Resolution.ParameterInputs {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, arg := range args {
			f := g.Scope.Files[arg.Callee.Path]
			if !arg.Callee.IsDeclaration() || !x.validRef(arg.Callee) || f.Values == nil || sites[arg.Site] == nil || !Invokes(sites[arg.Site].Targets, arg.Callee) {
				return fmt.Errorf("invalid argument at %v for %v", arg.Site, entry)
			}
			params := f.Values.ParameterSites[f.Declarations[arg.Callee.Declaration].NameSpan]
			if arg.Slot < 0 || arg.Slot >= len(params) || entry.Path != arg.Callee.Path || params[arg.Slot] != entry.Span {
				return fmt.Errorf("invalid argument slot %d for %v", arg.Slot, entry)
			}
		}
	}
	d := &g.Resolution.InterfaceDispatch
	for path, calls := range d.Calls {
		for _, call := range calls {
			if call.CallIndex < 0 || call.CallIndex >= len(g.Calls[path]) {
				return fmt.Errorf("%s: invalid dispatch call %d", path, call.CallIndex)
			}
		}
	}
	count := 0
	for method, candidates := range d.ByMethod {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, c := range candidates {
			if c.ArgumentIndex < 0 || c.ArgumentIndex >= len(d.Arguments) || !x.validRef(method) || !x.validRef(c.Method) {
				return fmt.Errorf("invalid dispatch candidate for %v", method)
			}
			count++
		}
	}
	if count != d.CandidateCount {
		return fmt.Errorf("dispatch index has %d candidates, expected %d", count, d.CandidateCount)
	}
	return ctx.Err()
}

// VerifyFinal checks the same evidence, locations and navigation ordinals
// required of a serialized result, before the backend can consume them.
func (g *Graph) VerifyFinal(ctx context.Context) error {
	if err := g.Verify(ctx); err != nil {
		return err
	}
	return g.verifyArtifact(ctx)
}
