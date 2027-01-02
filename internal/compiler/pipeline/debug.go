package pipeline

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// The context spans both halves of a direct compilation. A checkpoint
// deliberately does not retain writers or settings for the next process.
type debugKey struct{}

type observerKey struct{}

// WithStageObserver enables synchronous verifier samples for one build.
// The observer receives no compiler state and cannot retain the working IR.
// +link=component://docs/verifier/resources.md
func WithStageObserver(ctx context.Context, observe func(string)) context.Context {
	return context.WithValue(ctx, observerKey{}, observe)
}

func ObserveStage(ctx context.Context, stage string) {
	if observe, _ := ctx.Value(observerKey{}).(func(string)); observe != nil {
		observe(stage)
	}
}

func WithDebug(ctx context.Context, opts pkg.CompilerDebug) context.Context {
	return context.WithValue(ctx, debugKey{}, opts)
}

func debug(ctx context.Context) pkg.CompilerDebug {
	opts, _ := ctx.Value(debugKey{}).(pkg.CompilerDebug)
	return opts
}

// Trace each decision at discovery time so a later revisit can explain
// why an import that was initially deferred entered the graph.
// +link=component://docs/scheduler.md#按导出名追踪
func traceCallerImports(ctx context.Context, f ir.Facts, target ir.CallerDemand, demand ir.ImportDemand) error {
	w := debug(ctx).Trace
	if w == nil {
		return nil
	}
	kinds := [...]string{
		ir.NoDemand: "NoDemand", ir.NamedExports: "NamedExports",
		ir.AllExports: "AllExports", ir.DependencyClosure: "DependencyClosure",
	}
	for i, d := range demand {
		if _, err := fmt.Fprintf(w, "goal=callers target=%q path=%q import=%q demand=%s\n", target.Name, f.Path, f.Imports[i].Path, kinds[d.Kind]); err != nil {
			return fmt.Errorf("trace caller imports: %w", err)
		}
	}
	return nil
}

type counts struct {
	entities, edges, bindings, selections, calls, targets, uses, findings int
	evidence, proofs, types, flow                                         int
}

func (c *compilation) counts() counts {
	n := counts{entities: len(c.Nodes), edges: len(c.Edges), bindings: len(c.Bindings), selections: len(c.Selections),
		evidence: c.EvidenceCount, proofs: c.ProofCount(), types: c.Values.Steps, flow: c.FlowSteps}
	for range c.Findings() {
		n.findings++
	}
	for _, sites := range c.Calls {
		n.calls += len(sites)
		for i := range sites {
			n.targets += len(sites[i].Targets)
		}
	}
	for _, uses := range c.Uses {
		n.uses += len(uses)
	}
	return n
}

func (c *compilation) runStep(ctx context.Context, trace io.Writer, phase string, p step) error {
	var before counts
	var start time.Time
	if trace != nil {
		before = c.counts()
		start = time.Now()
	}
	err := p.run(ctx)
	if err == nil {
		err = c.check(ctx)
	}
	if trace == nil {
		return err
	}
	elapsed := time.Since(start)
	after := c.counts()
	_, writeErr := fmt.Fprintf(trace, "phase=%q pass=%q unit=%q duration=%s ok=%t entities=%+d edges=%+d bindings=%+d selections=%+d calls=%+d targets=%+d uses=%+d findings=%+d evidence=%+d proofs=%+d type_steps=%+d flow_steps=%+d\n",
		phase, p.name, p.unit, elapsed, err == nil, after.entities-before.entities, after.edges-before.edges, after.bindings-before.bindings,
		after.selections-before.selections, after.calls-before.calls, after.targets-before.targets, after.uses-before.uses, after.findings-before.findings,
		after.evidence-before.evidence, after.proofs-before.proofs, after.types-before.types, after.flow-before.flow)
	if writeErr != nil {
		return errors.Join(err, fmt.Errorf("trace: %w", writeErr))
	}
	return err
}

// +spec=Render detached source identities and evidence only. Never expose
// a mutable graph, SDK object or file body to an observer.
// +link=component://docs/compiler/pipeline.md#阶段验证与调试
func (c *compilation) dump(ctx context.Context, out io.Writer, phase, path string) error {
	w := bufio.NewWriter(out)
	fmt.Fprintf(w, "--- %s ---\n", phase)
	include := func(p string) bool { return path == "" || path == p }
	ref := func(r ir.Ref) string {
		if r.IsDocument() {
			return r.Path
		}
		if r.IsDeclaration() {
			return fmt.Sprintf("%s#%s[%d]", r.Path, c.Nodes[r].QualifiedName, r.Declaration)
		}
		return r.Key
	}
	for _, p := range c.Scope.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !include(p) {
			continue
		}
		f := c.Scope.Files[p]
		for i, d := range f.Declarations {
			fmt.Fprintf(w, "%s:%d declare %q\n", p, d.NameSpan.Start, ref(ir.DeclarationRef(p, i)))
		}
	}
	for _, b := range c.Bindings {
		if !include(b.Path) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		refs := c.Scope.Files[b.Path].References
		if b.Reference < 0 || b.Reference >= len(refs) {
			return fmt.Errorf("%s: invalid binding ordinal %d", b.Path, b.Reference)
		}
		r := refs[b.Reference]
		fmt.Fprintf(w, "%s:%d bind %q", b.Path, r.Start, r.Name)
		for _, t := range b.Targets {
			fmt.Fprintf(w, " -> %q %s", ref(t.Ref), t.Confidence)
		}
		fmt.Fprintf(w, " basis=%q reason=%q\n", b.Basis, b.Reason)
	}
	var sites []ir.SourceLocation
	for at := range c.Selections {
		if include(at.Path) {
			sites = append(sites, at)
		}
	}
	slices.SortFunc(sites, func(a, b ir.SourceLocation) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Start, b.Start), cmp.Compare(a.End, b.End))
	})
	for _, at := range sites {
		if err := ctx.Err(); err != nil {
			return err
		}
		s := c.Selections[at]
		fmt.Fprintf(w, "%s:%d-%d select known=%t", at.Path, at.Start, at.End, s.Known)
		if receiver := s.Receiver.Symbol.Anchor; receiver.IsDeclaration() {
			fmt.Fprintf(w, " receiver=%q", ref(receiver))
		}
		for _, m := range s.Members {
			fmt.Fprintf(w, " -> %q %s", ref(m.Ref), m.Confidence)
		}
		fmt.Fprintln(w)
	}
	for _, p := range c.Scope.Names {
		if !include(p) {
			continue
		}
		f := c.Scope.Files[p]
		for _, site := range c.Calls[p] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if site.Ordinal < 0 || site.Ordinal >= len(f.Calls) {
				return fmt.Errorf("%s: invalid call ordinal %d", p, site.Ordinal)
			}
			call := f.Calls[site.Ordinal]
			fmt.Fprintf(w, "%s:%d call %q", p, call.Start, call.Name)
			for _, b := range site.Targets {
				fmt.Fprintf(w, " -> %q %s %s", ref(b.Target), b.Confidence, b.Basis)
			}
			fmt.Fprintf(w, " origin=%q level=%q gap=%q\n", site.Origin, site.Level, site.TargetGap())
		}
		for _, u := range c.Uses[p] {
			if err := ctx.Err(); err != nil {
				return err
			}
			fmt.Fprintf(w, "%s use %s[%d] origin=%q status=%q level=%q", p, u.Form, u.Ordinal, u.Origin, u.Status, u.Level)
			for _, b := range u.Bindings {
				fmt.Fprintf(w, " -> %q %s %s roles=%d", ref(b.Target), b.Confidence, b.Basis, b.Roles)
			}
			fmt.Fprintln(w)
		}
	}
	for _, e := range c.Edges {
		if err := ctx.Err(); err != nil {
			return err
		}
		if include(e.Path) {
			fmt.Fprintf(w, "%s:%d edge %s %q -> %q %s\n", e.Path, e.Span.Start, e.RelationKind, ref(e.Source), ref(e.Target), e.Confidence)
		}
	}
	for g := range c.Findings() {
		if include(g.Path) {
			if g.Module != 0 {
				fmt.Fprintf(w, "%s:%d module finding %q dynamic=%t\n", g.Path, g.Span.Start, g.Reference, g.Module == ir.ModuleDynamic)
				continue
			}
			fmt.Fprintf(w, "%s:%d finding %q reason=%q\n", g.Path, g.Span.Start, g.Code, g.Reason)
		}
	}
	return w.Flush()
}
