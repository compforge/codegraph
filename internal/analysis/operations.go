package analysis

import (
	"context"
	"iter"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// Use is an operation in this snapshot. Ordinal addresses the source table
// selected by Kind. Edges are positions in the canonical relation index.
// A direct import and the final declaration dependency may have different targets.
type Use struct {
	Kind                      pkg.RelationKind
	Ordinal, Owner, Decorated int
	Direct                    *Ref
	Edges                     []int
}

func (u Use) Syntax(f Facts) (string, string, Span) {
	switch u.Kind {
	case pkg.Calls:
		c := f.Calls[u.Ordinal]
		return c.Name, c.Receiver, c.Span
	case pkg.Extends, pkg.Implements:
		h := f.TypeRelations[u.Ordinal]
		return h.Name, h.Module, h.Span
	case pkg.UsesResource:
		r := f.ResourceReferences[u.Ordinal]
		return r.Name, r.Receiver, r.Span
	default:
		r := f.References[u.Ordinal]
		return r.Name, r.Receiver, r.Span
	}
}

// CallSite records one application after semantic classification. The callee
// can bind to an interface while dispatch contributes additional targets.
type CallSite struct {
	Ordinal, Owner int
	Callee         *ReferenceBinding
	Targets        []TargetProof
	Gap            string
}

type TargetProof struct {
	Target     Ref
	Basis      string
	Confidence Confidence
	Location   *SourceLocation
}

// +spec=Only an application's own callee binding can reclassify it as a conversion.
// +link=component://docs/build.md
func (g *SemanticGraph) Classify(ctx context.Context) error {
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for i, c := range f.Calls {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := CallSite{Ordinal: i, Owner: EnclosingDeclaration(f, c.Span)}
			if n, ok := g.callees[SourceLocation{path, c.NameSpan}]; ok {
				site.Callee = &g.Bindings[n]
				if site.Callee.Operation == TypeConversion {
					continue
				}
			}
			g.Calls[path] = append(g.Calls[path], site)
		}
	}
	g.callees = nil
	return nil
}

func (g *SemanticGraph) CandidateCalls(f Facts) iter.Seq2[*CallSite, Call] {
	return func(yield func(*CallSite, Call) bool) {
		for i := range g.Calls[f.Path] {
			site := &g.Calls[f.Path][i]
			c := f.Calls[site.Ordinal]
			if (f.External == nil || !f.External.Call(c)) && !yield(site, c) {
				return
			}
		}
	}
}

func (g *SemanticGraph) BindCall(site *CallSite, limit int, proofs ...TargetProof) error {
	if len(proofs) > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	g.proofs += len(proofs)
	site.Targets = append(site.Targets, proofs...)
	return nil
}

// Operation describes what a source occurrence does, independently of its
// publication. Multiple operations can share a token (read, write, capture).
type Operation struct {
	Use
	Targets []TargetProof
}

// RecordOperations consumes bound names and dispatch results, including
// failed lookups. It makes no dependency edges.
func (g *SemanticGraph) RecordOperations(ctx context.Context) error {
	refs := make(map[string][]int)
	for i, b := range g.Bindings {
		refs[b.Path] = append(refs[b.Path], i)
	}
	for _, path := range g.Scope.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		calls := map[Span]*CallSite{}
		for i := range g.Calls[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := &g.Calls[path][i]
			c := f.Calls[site.Ordinal]
			if c.NameSpan.End > c.NameSpan.Start {
				calls[c.NameSpan] = site
			}
			direct := directImport(g.Index, f, c.Name, c.Receiver, c.Span, c.Imported)
			g.Operations[path] = append(g.Operations[path], Operation{
				Use:     Use{Kind: pkg.Calls, Ordinal: site.Ordinal, Owner: site.Owner, Direct: direct},
				Targets: site.Targets,
			})
			if site.Gap != "" && len(site.Targets) == 0 {
				name := c.Name
				if f.Language == "go" && c.Receiver != "" {
					name = c.Receiver + "." + name
				}
				g.Gaps = append(g.Gaps, Gap{Path: path, Span: c.Span, Code: site.Gap, Reference: name, Relation: string(pkg.Calls)})
			}
		}
		bound := make([]*ReferenceBinding, len(f.References))
		for _, id := range refs[path] {
			b := &g.Bindings[id]
			bound[b.Reference] = b
		}
		for i, r := range f.References {
			if err := ctx.Err(); err != nil {
				return err
			}
			_, local := f.Local(r)
			if !r.Candidate(local) {
				continue
			}
			g.reference(f, i, bound[i], calls[r.Span], local)
		}
	}
	return nil
}

// +spec=Only the matching callee can suppress a name read or an unresolved reference.
// +link=component://docs/build.md
func (g *SemanticGraph) reference(f Facts, i int, b *ReferenceBinding, call *CallSite, local MatchState) {
	r := f.References[i]
	direct := directImport(g.Index, f, r.Name, r.Receiver, r.Span, local == NotApplicable)
	ops := g.Operations[f.Path]
	first := len(ops)
	add := func(kind pkg.RelationKind, proof TargetProof) {
		for j := first; j < len(ops); j++ {
			if ops[j].Kind == kind {
				ops[j].Targets = append(ops[j].Targets, proof)
				return
			}
		}
		op := Operation{Use: Use{Kind: kind, Ordinal: i, Owner: r.Owner, Decorated: r.Decorated, Direct: direct}}
		if proof.Target != (Ref{}) {
			op.Targets = []TargetProof{proof}
		}
		ops = append(ops, op)
	}
	kind := r.UseKind()
	if b != nil {
		kind = b.Operation
		// Dispatch candidates do not prove a lexical binding. Only another
		// diagnostic at the callee token can cover this gap.
		if b.State == Unresolved && (call == nil || call.Gap == "" || len(call.Targets) > 0) {
			g.Gaps = append(g.Gaps, Gap{Path: f.Path, Code: "unresolved_reference", Reference: r.Name, Relation: string(r.UseKind()), Span: r.Span, Reason: b.Reason})
		}
		for _, t := range b.Targets {
			op := kind
			proof := TargetProof{Target: t.Ref, Confidence: t.Confidence, Basis: b.Basis}
			switch op {
			case TypeConversion:
				op = pkg.UsesType
			case ReadWriteUse:
				add(pkg.Reads, proof)
				op = pkg.Writes
			case CallTargetUse, NameUse, CompositeKeyUse:
				if kind == CallTargetUse && call.invokes(t.Ref) && t.IsDeclaration() && g.Scope.Files[t.Path].Declarations[t.Declaration].IsCallable() {
					continue
				}
				op = pkg.Reads
				if g.Index.Entities[t.Ref].IsType() && (kind == CallTargetUse || f.Language == "go") {
					op = pkg.UsesType
				}
			}
			add(op, proof)
			if (op == pkg.Reads || op == pkg.Writes) && g.Index.isCapture(SourceRef(f.Path, r.Owner), t.Ref) {
				add(pkg.Captures, proof)
			}
		}
	}
	// Without a target, use the syntactic role. In particular a composite
	// key cannot be classified as a field write until its type is known.
	if len(ops) == first {
		switch r.UseKind() {
		case NameUse, CompositeKeyUse:
			add(pkg.Reads, TargetProof{})
		case ReadWriteUse:
			add(pkg.Reads, TargetProof{})
			add(pkg.Writes, TargetProof{})
		default:
			if r.Kind.IsPublic() {
				add(r.Kind, TargetProof{})
			}
		}
	}
	g.Operations[f.Path] = ops
}
func (s *CallSite) invokes(target Ref) bool {
	if s != nil {
		for _, p := range s.Targets {
			if p.Target == target {
				return true
			}
		}
	}
	return false
}

// Project records canonical dependency evidence and navigation from one
// operation. No adapter or syntax classification runs during publication.
func (g *SemanticGraph) Project(ctx context.Context) error {
	x := g.Index
	x.Uses = make(map[string][]Use)
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for _, op := range g.Operations[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			u := op.Use
			_, _, at := u.Syntax(f)
			for _, p := range op.Targets {
				e := Edge{Source: SourceRef(path, u.Owner), Target: p.Target, Kind: u.Kind, Path: path, Span: at,
					Evidence: []Evidence{{Basis: p.Basis, Confidence: p.Confidence, Location: p.Location}}}
				x.Add(e)
				if err := x.Err(); err != nil {
					return err
				}
				id := x.edgeIDs[edgeKey{e.Source, e.Target, e.Kind, e.Path, e.Span}]
				if !slices.Contains(u.Edges, id) {
					u.Edges = append(u.Edges, id)
				}
			}
			x.Uses[path] = append(x.Uses[path], u)
		}
	}
	return nil
}

// Explicit type clauses are structural edges from Bind. Derived method
// contracts do not introduce a new source occurrence.
func (g *SemanticGraph) RecordTypeUses(ctx context.Context) error {
	type clause struct {
		owner Ref
		kind  pkg.RelationKind
		span  Span
	}
	edges := map[clause][]int{}
	for i, e := range g.Index.Edges {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.Kind != pkg.Extends && e.Kind != pkg.Implements {
			continue
		}
		k := clause{e.Source, e.Kind, e.Span}
		edges[k] = append(edges[k], i)
	}
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for i, h := range f.TypeRelations {
			if err := ctx.Err(); err != nil {
				return err
			}
			kind := pkg.RelationKind(h.Kind)
			ids := edges[clause{SourceRef(path, h.Owner), kind, h.Span}]
			direct := directImport(g.Index, f, h.Name, h.Module, h.Span, !h.Blocked)
			g.Operations[path] = append(g.Operations[path], Operation{Use: Use{Kind: kind, Ordinal: i, Owner: h.Owner, Direct: direct, Edges: ids}})
		}
	}
	return nil
}

func directImport(index *Index, f Facts, name, receiver string, span Span, allowed bool) *Ref {
	if allowed && receiver == "" {
		if ref, ok := LocalImport(f, name, span); ok {
			return &ref
		}
		if f.Language == "go" {
			for i := range f.Imports {
				ref := ImportItemRef(f.Path, i, -1)
				item := index.Entities[ref]
				if item.Binding != nil && item.Binding.Form == "namespace" && item.Binding.LocalName == name {
					return &ref
				}
			}
		}
	}
	return nil
}
