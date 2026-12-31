package ir

import (
	"context"
	"encoding/gob"
	"fmt"

	"github.com/compforge/codegraph/pkg"
)

// fileInputRecord carries call and discovery inputs in one
// document. Syntax and bindings are shared through graphRecord. Original
// ordinals distinguish sites sharing a span.
// +link=component://docs/ir/README.md#恢复依赖分析
type fileInputRecord struct {
	Path                          string
	Rules                         DiscoveryRules
	CallImports, ReferenceImports map[int]DirectImport
	ConversionCount               int
	Calls                         []callRecord
	References                    []referenceRecord
	Declarations                  []declarationInput
	Values                        *ValueFlow
	Reaching                      ReachingDefinitions
	Selections                    map[Span]selectionRecord
}

type declarationInput struct {
	Name, Accessor                      string
	NameSpan, SignatureSpan, Span       Span
	ImmutableBinding, ReplaceableMethod bool
}

type callRecord struct {
	Qualifier                                    *Ref
	Ordinal, Owner                               int
	NameSpan, CalleeExpression                   Span
	TypeArguments                                []Span
	Hints                                        []CallTarget
	Imported, Blocked, Builtin, ComputedReceiver bool
	Origin                                       pkg.TargetOrigin
	Excluded                                     bool
}

type referenceRecord struct {
	Owner, Decorated int
	Included         bool
	Origin           uint8
}

// EncodeCheckpoint writes the semantic graph, then streams inputs
// one document at a time in scope order.
// +spec=Never serialize the adapter, lexical indexes or callee pointers.
// +link=component://docs/ir/README.md#恢复依赖分析
func (g *Graph) EncodeCheckpoint(ctx context.Context, enc *gob.Encoder) error {
	if g.Plan.StructureOnly || g.Index.Occurrences != nil || !g.Resolution.Arguments.Empty() {
		return fmt.Errorf("expected graph before call resolution")
	}
	v, err := g.View(ctx)
	if err != nil {
		return err
	}
	if err := encodeGraph(ctx, enc, v); err != nil {
		return err
	}
	if err := enc.Encode(g.resolutionRecord()); err != nil {
		return fmt.Errorf("encode call resolution inputs: %w", err)
	}
	sites := map[string][]Span{}
	for loc := range g.Selections {
		if err := ctx.Err(); err != nil {
			return err
		}
		sites[loc.Path] = append(sites[loc.Path], loc.Span)
	}
	for _, path := range g.Scope.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, inputs := g.Scope.Files[path], g.Discovery[path]
		if inputs == nil {
			return fmt.Errorf("%s: missing dependency inputs", path)
		}
		d := fileInputRecord{
			Values: f.Values, Reaching: g.Index.Reaching[path],
			Declarations: make([]declarationInput, len(f.Declarations)),
			Path:         path, Rules: inputs.Rules,
			CallImports: inputs.CallImports, ReferenceImports: inputs.ReferenceImports,
			ConversionCount: len(f.Calls) - len(g.Calls[path]),
			Calls:           make([]callRecord, len(g.Calls[path])),
			References:      make([]referenceRecord, len(f.References)),
		}
		for i, decl := range f.Declarations {
			d.Declarations[i] = declarationInput{decl.Name, decl.Accessor, decl.NameSpan, decl.SignatureSpan, decl.Span, decl.ImmutableBinding, decl.ReplaceableMethod}
		}
		if len(sites[path]) > 0 {
			d.Selections = make(map[Span]selectionRecord, len(sites[path]))
			for _, at := range sites[path] {
				d.Selections[at] = selectedOperands(g.Selections[SourceLocation{Path: path, Span: at}])
			}
		}
		for i, site := range g.Calls[path] {
			if len(site.Targets) != 0 || site.Unbound != UncheckedCallee || site.dispatchComplete {
				return fmt.Errorf("%s: call %d already resolved", path, site.Ordinal)
			}
			c := f.Calls[site.Ordinal]
			d.Calls[i] = callRecord{Ordinal: site.Ordinal, Qualifier: site.Qualifier, Owner: site.Owner, Origin: site.Origin, Excluded: site.Excluded,
				NameSpan: c.NameSpan, CalleeExpression: c.CalleeExpression, TypeArguments: c.TypeArguments, Hints: c.Targets,
				Imported: c.Imported, Blocked: c.Blocked, Builtin: c.Builtin, ComputedReceiver: c.ComputedReceiver}
		}
		for i, site := range inputs.References {
			r := f.References[i]
			d.References[i] = referenceRecord{r.Owner, r.Decorated, site.Included, site.origin}
		}
		if err := enc.Encode(&d); err != nil {
			return fmt.Errorf("%s: encode discovery inputs: %w", path, err)
		}
	}
	return ctx.Err()
}

// DecodeCheckpoint restores call and discovery inputs and the indexes needed to finish analysis.
// +spec=Existing edges retain their original IDs and consume budget exactly once.
// +link=component://docs/ir/README.md#恢复依赖分析
func DecodeCheckpoint(ctx context.Context, dec *gob.Decoder, plan AnalysisPlan, limits Limits) (*Graph, error) {
	result, err := decodeGraph(ctx, dec)
	if err != nil {
		return nil, err
	}
	x := result.Index
	if plan.StructureOnly || len(x.Occurrences) != 0 {
		return nil, fmt.Errorf("expected graph before call resolution")
	}
	x.Occurrences = nil
	x.limits = limits
	if len(x.Nodes) > limits.Entities || len(x.Edges) > limits.Relations {
		return nil, fmt.Errorf("checkpoint exceeds entity or relation budget")
	}
	x.members = make(map[Ref]map[string][]Ref)
	x.edgeIDs = make(map[uint64]int, len(x.Edges))
	for id, edge := range x.Edges {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch edge.RelationKind {
		case pkg.Uses, pkg.Calls, pkg.Reads, pkg.Writes, pkg.UsesType, pkg.Captures, pkg.UsesResource, pkg.Decorates, DecoratorBinding:
			return nil, fmt.Errorf("%s: premature %s dependency", edge.Path, edge.RelationKind)
		}
		slot, _, exists := x.edgeSlot(edge.Key())
		if exists {
			return nil, fmt.Errorf("duplicate edge %d", id)
		}
		x.edgeIDs[slot] = id
		if edge.RelationKind == pkg.Contains {
			x.indexMembership(&x.Edges[id])
		}
		if len(edge.Evidence) > limits.Evidence-x.EvidenceCount {
			return nil, fmt.Errorf("checkpoint exceeds evidence budget at edge %d", id)
		}
		x.EvidenceCount += len(edge.Evidence)
	}
	g := &Graph{Result: *result, Scope: NewAnalysisScope(x.Files), Plan: plan}
	var r resolutionRecord
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("decode call resolution inputs: %w", err)
	}
	if err := r.restore(ctx, g); err != nil {
		return nil, err
	}
	if err := g.decodeFiles(ctx, dec); err != nil {
		return nil, err
	}
	if err := g.VerifyCallInputs(ctx); err != nil {
		return nil, err
	}
	return g, nil
}

// Rebuild lookup indexes from bindings without charging proofs.
func (g *Graph) decodeFiles(ctx context.Context, dec *gob.Decoder) error {
	defer g.Classification.Release()
	for _, gap := range g.Gaps {
		switch gap.Code {
		case "unresolved_call", "dynamic_call", "dynamic_reference", "unresolved_reference", "unresolved_resource", "resource_not_loaded":
			return fmt.Errorf("%s: premature %s diagnostic", gap.Path, gap.Code)
		}
	}
	for i := range g.Bindings {
		if err := ctx.Err(); err != nil {
			return err
		}
		b := &g.Bindings[i]
		if (len(b.Targets) == 0 && b.State != Unresolved) ||
			(len(b.Targets) != 0 && b.State != Bound && b.State != Candidates) {
			return fmt.Errorf("%s: inconsistent binding state at reference %d", b.Path, b.Reference)
		}
		f := g.Scope.Files[b.Path]
		g.indexCallee(b.Path, f.References[b.Reference], i)
		g.IndexReferenceBinding(i)
	}
	g.Calls = make(map[string][]CallSite)
	for _, path := range g.Scope.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		var d fileInputRecord
		if err := dec.Decode(&d); err != nil {
			return fmt.Errorf("%s: decode discovery inputs: %w", path, err)
		}
		if err := d.restore(g, g.Scope.Files[path]); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return ctx.Err()
}

func (d *fileInputRecord) restore(g *Graph, f Facts) error {
	if len(d.Declarations) != len(f.Declarations) || d.ConversionCount < 0 || d.ConversionCount != len(f.Calls)-len(d.Calls) ||
		d.Path != f.Path || len(d.References) != len(f.References) || len(g.Uses[f.Path]) != len(f.TypeRelations) {
		return fmt.Errorf("inconsistent discovery tables")
	}
	for i, decl := range d.Declarations {
		if !inSource(decl.NameSpan, f.Source) || !inSource(decl.Span, f.Source) || !inSource(decl.SignatureSpan, f.Source) {
			return fmt.Errorf("invalid declaration input %d", i)
		}
		out := &f.Declarations[i]
		out.Name, out.Accessor, out.NameSpan, out.SignatureSpan, out.Span = decl.Name, decl.Accessor, decl.NameSpan, decl.SignatureSpan, decl.Span
		out.ImmutableBinding, out.ReplaceableMethod = decl.ImmutableBinding, decl.ReplaceableMethod
	}
	if d.Values != nil {
		for at, decl := range d.Values.FunctionLiterals {
			if !inSource(at, f.Source) || decl < 0 || decl >= len(f.Declarations) {
				return fmt.Errorf("invalid function literal %v", at)
			}
		}
	}
	f.Values = d.Values
	g.Scope.Files[f.Path] = f
	g.Index.Reaching[f.Path] = d.Reaching
	for at, r := range d.Selections {
		if !inSource(at, f.Source) {
			return fmt.Errorf("invalid selection site %v", at)
		}
		s, err := r.restore(g.Index)
		if err != nil {
			return fmt.Errorf("selection %v: %w", at, err)
		}
		g.Selections[SourceLocation{Path: f.Path, Span: at}] = s
	}
	validOwner := func(i int) bool { return i >= -1 && i < len(f.Declarations) }
	validImport := func(item *Ref) bool {
		if item == nil {
			return false
		}
		e := g.Index.Nodes[*item]
		return e.NodeKind == pkg.Import && e.Location != nil && e.Location.Path == f.Path
	}
	for i, u := range g.Uses[f.Path] {
		if !u.IsHeritage() || u.Ordinal != i || u.Direct != nil && !validImport(u.Direct) {
			return fmt.Errorf("invalid heritage use %d before discovery", i)
		}
		for _, b := range u.Bindings {
			if b.Roles != RoleType {
				return fmt.Errorf("invalid heritage role at %d", i)
			}
		}
	}
	for i, r := range f.ResourceReferences {
		if !validOwner(r.Owner) {
			return fmt.Errorf("invalid resource owner at %d", i)
		}
	}
	inputs := g.DiscoveryFor(f.Path)
	inputs.Rules = d.Rules
	inputs.CallImports, inputs.ReferenceImports = d.CallImports, d.ReferenceImports
	for i, ref := range d.References {
		r := &f.References[i]
		switch r.UseKind() {
		case NameUse, CompositeKeyUse, CallTargetUse, ReadWriteUse, pkg.Reads, pkg.Writes, pkg.UsesType, pkg.Decorates:
		default:
			return fmt.Errorf("invalid reference kind %q at %d", r.Kind, i)
		}
		if int(ref.Origin) >= len(referenceOrigins) || !validOwner(ref.Owner) || r.Kind == pkg.Decorates && !validOwner(ref.Decorated) {
			return fmt.Errorf("invalid reference input %d", i)
		}
		if (referenceOrigins[ref.Origin] == pkg.OriginRepository) != (inputs.References[i].Origin() == pkg.OriginRepository) {
			return fmt.Errorf("inconsistent binding origin at reference %d", i)
		}
		r.Owner, r.Decorated = ref.Owner, ref.Decorated
		inputs.References[i] = ReferenceInput{Included: ref.Included, origin: ref.Origin}
	}
	for i, direct := range d.ReferenceImports {
		if i < 0 || i >= len(d.References) || !d.References[i].Included || !validImport(direct.Item) {
			return fmt.Errorf("invalid direct import for reference %d", i)
		}
	}
	calls := make([]CallSite, len(d.Calls))
	last, imports := -1, 0
	for i, c := range d.Calls {
		if c.Ordinal <= last || c.Ordinal >= len(f.Calls) || !validOwner(c.Owner) || !inSource(c.NameSpan, f.Source) || !inSource(c.CalleeExpression, f.Source) {
			return fmt.Errorf("invalid call input %d", c.Ordinal)
		}
		syntax := &f.Calls[c.Ordinal]
		syntax.NameSpan, syntax.CalleeExpression = c.NameSpan, c.CalleeExpression
		syntax.TypeArguments, syntax.Targets = c.TypeArguments, c.Hints
		syntax.Blocked, syntax.Builtin, syntax.Imported, syntax.ComputedReceiver = c.Blocked, c.Builtin, c.Imported, c.ComputedReceiver
		callee := syntax.CalleeSpan()
		if callee.Start != callee.End && (callee.Start < syntax.Start || callee.End > syntax.End) {
			return fmt.Errorf("callee outside call %d", c.Ordinal)
		}
		last = c.Ordinal
		if c.Qualifier != nil && (syntax.Receiver == "" || c.ComputedReceiver || !g.Index.namespaceImport(f.Path, *c.Qualifier)) {
			return fmt.Errorf("invalid namespace qualifier for call %d", c.Ordinal)
		}
		if direct, ok := d.CallImports[c.Ordinal]; ok {
			if c.Qualifier != nil || !validImport(direct.Item) {
				return fmt.Errorf("invalid direct import for call %d", c.Ordinal)
			}
			imports++
		}
		if c.Origin != "" && c.Origin != pkg.OriginUnknown && !c.Origin.OutsideRepository() || c.Excluded && !c.Origin.OutsideRepository() {
			return fmt.Errorf("invalid call origin %d", c.Ordinal)
		}
		calls[i] = CallSite{Ordinal: c.Ordinal, Qualifier: c.Qualifier, Owner: c.Owner, Origin: c.Origin, Excluded: c.Excluded, Callee: g.CalleeAt(f.Path, callee)}
		g.EvaluateCall(&calls[i])
	}
	if imports != len(d.CallImports) {
		return fmt.Errorf("direct import for missing call")
	}
	g.Calls[f.Path] = calls
	return nil
}
