package ir

import (
	"context"
	"encoding/gob"
	"fmt"

	"github.com/compforge/codegraph/pkg"
)

// fileDiscoveryRecord carries the inputs needed to discover uses in one
// document. Syntax and bindings are shared through graphRecord. Original
// ordinals distinguish sites sharing a span.
// +link=component://docs/ir.md#恢复依赖分析
type fileDiscoveryRecord struct {
	Path                          string
	Rules                         DiscoveryRules
	CallImports, ReferenceImports map[int]DirectImport
	ConversionCount               int
	Calls                         []callRecord
	References                    []referenceRecord
}

type callRecord struct {
	Ordinal, Owner int
	Callee         Span
	Targets        []UseBinding
	Origin         pkg.TargetOrigin
	Gap            string
}

type referenceRecord struct {
	Owner, Decorated int
	Included         bool
	Origin           uint8
}

// EncodeCheckpoint writes the semantic graph, then buffers discovery inputs
// one document at a time in scope order.
// +spec=Never serialize the adapter, lexical indexes or callee pointers.
// +link=component://docs/ir.md#恢复依赖分析
func (g *Graph) EncodeCheckpoint(ctx context.Context, enc *gob.Encoder) error {
	if err := encodeGraph(ctx, enc, g.View()); err != nil {
		return err
	}
	if err := enc.Encode(len(g.Scope.Names)); err != nil {
		return err
	}
	for _, path := range g.Scope.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, inputs := g.Scope.Files[path], g.Discovery[path]
		d := fileDiscoveryRecord{
			Path: path, Rules: inputs.Rules,
			CallImports: inputs.CallImports, ReferenceImports: inputs.ReferenceImports,
			ConversionCount: len(f.Calls) - len(g.Calls[path]),
			Calls:           make([]callRecord, len(g.Calls[path])),
			References:      make([]referenceRecord, len(f.References)),
		}
		for i, site := range g.Calls[path] {
			d.Calls[i] = callRecord{site.Ordinal, site.Owner, f.Calls[site.Ordinal].CalleeSpan(), site.Targets, site.Origin, site.Gap}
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

// DecodeCheckpoint restores discovery inputs and the indexes needed to finish analysis.
// +spec=Existing edges retain their original IDs and consume budget exactly once.
// +link=component://docs/ir.md#恢复依赖分析
func DecodeCheckpoint(ctx context.Context, dec *gob.Decoder, plan AnalysisPlan, limits Limits) (*Graph, error) {
	g, err := decodeGraph(ctx, dec)
	if err != nil {
		return nil, err
	}
	x := g.Index
	if plan.StructureOnly || len(x.Occurrences) != 0 {
		return nil, fmt.Errorf("expected graph before dependency discovery")
	}
	x.Occurrences = nil
	x.limits = limits
	if len(x.Entities) > limits.Entities || len(x.Edges) > limits.Relations {
		return nil, fmt.Errorf("checkpoint exceeds entity or relation budget")
	}
	x.edgeIDs = make(map[edgeKey]int, len(x.Edges))
	for id, edge := range x.Edges {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch edge.Kind {
		case pkg.Uses, pkg.Calls, pkg.Reads, pkg.Writes, pkg.UsesType, pkg.Captures, pkg.UsesResource, pkg.Decorates, DecoratorBinding:
			return nil, fmt.Errorf("%s: premature %s dependency", edge.Path, edge.Kind)
		}
		key := edge.identity()
		if _, exists := x.edgeIDs[key]; exists {
			return nil, fmt.Errorf("duplicate edge %d", id)
		}
		x.edgeIDs[key] = id
		if len(edge.Evidence) > limits.Evidence-x.EvidenceCount {
			return nil, fmt.Errorf("checkpoint exceeds evidence budget at edge %d", id)
		}
		x.EvidenceCount += len(edge.Evidence)
	}
	g.Scope, g.Plan = NewBuildScope(x.Files, ""), plan
	if err := g.decodeDiscovery(ctx, dec); err != nil {
		return nil, err
	}
	return g, nil
}

// decodeDiscovery extends the decoded checkpoint with the inputs for
// DiscoverUses. Rebuild lookup indexes from bindings without charging proofs.
func (g *Graph) decodeDiscovery(ctx context.Context, dec *gob.Decoder) error {
	var count int
	if err := dec.Decode(&count); err != nil {
		return err
	}
	if count != len(g.Scope.Names) {
		return fmt.Errorf("inconsistent discovery document count %d", count)
	}
	for _, gap := range g.Gaps {
		switch gap.Code {
		case "unresolved_call", "dynamic_call", "unresolved_reference", "unresolved_resource", "resource_not_loaded":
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
		var d fileDiscoveryRecord
		if err := dec.Decode(&d); err != nil {
			return fmt.Errorf("%s: decode discovery inputs: %w", path, err)
		}
		if err := d.restore(g, g.Scope.Files[path]); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return ctx.Err()
}

func (d *fileDiscoveryRecord) restore(g *Graph, f Facts) error {
	if d.ConversionCount < 0 || d.ConversionCount != len(f.Calls)-len(d.Calls) ||
		d.Path != f.Path || len(d.References) != len(f.References) || len(g.Uses[f.Path]) != len(f.TypeRelations) {
		return fmt.Errorf("inconsistent discovery tables")
	}
	validOwner := func(i int) bool { return i >= -1 && i < len(f.Declarations) }
	validImport := func(item *Ref) bool {
		if item == nil {
			return false
		}
		e := g.Index.Entities[*item]
		return e.Kind == pkg.Import && e.Location != nil && e.Location.Path == f.Path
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
		if c.Ordinal <= last || c.Ordinal >= len(f.Calls) || !validOwner(c.Owner) || !inSource(c.Callee, f.Source) {
			return fmt.Errorf("invalid call input %d", c.Ordinal)
		}
		span := f.Calls[c.Ordinal].Span
		if c.Callee.Start != c.Callee.End && (c.Callee.Start < span.Start || c.Callee.End > span.End) {
			return fmt.Errorf("callee outside call %d", c.Ordinal)
		}
		last = c.Ordinal
		if direct, ok := d.CallImports[c.Ordinal]; ok {
			if !validImport(direct.Item) {
				return fmt.Errorf("invalid direct import for call %d", c.Ordinal)
			}
			imports++
		}
		if c.Origin != "" && c.Origin != pkg.OriginUnknown && !c.Origin.OutsideRepository() ||
			c.Gap != "" && c.Gap != "dynamic_call" && c.Gap != "unresolved_call" {
			return fmt.Errorf("invalid call resolution %d", c.Ordinal)
		}
		for _, target := range c.Targets {
			if _, ok := g.Index.Entities[target.Target]; !ok || target.Roles != RoleCall || !target.Confidence.Valid() || !g.Index.validLocation(target.Location) {
				return fmt.Errorf("invalid call proof %d", c.Ordinal)
			}
		}
		f.Calls[c.Ordinal].CalleeExpression = c.Callee
		calls[i] = CallSite{Ordinal: c.Ordinal, Owner: c.Owner, Targets: c.Targets, Origin: c.Origin, Gap: c.Gap, Callee: g.CalleeAt(f.Path, c.Callee)}
	}
	if imports != len(d.CallImports) {
		return fmt.Errorf("direct import for missing call")
	}
	g.Calls[f.Path] = calls
	return nil
}
