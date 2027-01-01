package ir

import (
	"hash/maphash"
	"slices"
	"sort"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/identity"
)

var (
	_ identity.Keyed[EdgeKey]     = Edge{}
	_ identity.Keyed[EvidenceKey] = Evidence{}
)

// EdgeKey identifies a semantic edge within one compilation. Independent
// proofs contribute to the same edge.
// +link=component://docs/resource.md#结构化身份与图-id
type EdgeKey struct {
	Source, Target Ref
	Kind           pkg.RelationKind
	Path           string
	Span           Span
}

// EdgeProof is one contribution from a pass that batches structural relations.
type EdgeProof struct {
	Key      EdgeKey
	Evidence Evidence
}

// EvidenceKey compares locations by value and distinguishes absent locations
// from an explicit zero-width span.
// +link=component://docs/resource.md#结构化身份与图-id
type EvidenceKey struct {
	Basis      string
	Confidence Confidence
	Location   SourceLocation
	Located    bool
}

func (e Evidence) Key() EvidenceKey {
	k := EvidenceKey{Basis: e.Basis, Confidence: e.Confidence}
	if e.Location != nil {
		k.Location, k.Located = *e.Location, true
	}
	return k
}

func (a EvidenceKey) less(b EvidenceKey) bool {
	if a.Basis != b.Basis {
		return a.Basis < b.Basis
	}
	if a.Confidence != b.Confidence {
		return b.Confidence.AtLeast(a.Confidence)
	}
	if a.Located != b.Located {
		return !a.Located
	}
	if a.Location.Path != b.Location.Path {
		return a.Location.Path < b.Location.Path
	}
	if a.Location.Start != b.Location.Start {
		return a.Location.Start < b.Location.Start
	}
	return a.Location.End < b.Location.End
}

// GrowEdges reserves space for likely additions without charging them.
// +spec=Only registration knows whether a proof adds a new edge. Preserve
// existing IDs and never reserve beyond the remaining relation or evidence budget.
// +link=component://docs/resource.md#关系存储
func (x *Graph) GrowEdges(extra int) {
	if x.limits.Relations > 0 {
		extra = min(extra, x.limits.Relations-len(x.Edges))
	}
	if x.limits.Evidence > 0 {
		extra = min(extra, x.limits.Evidence-x.EvidenceCount)
	}
	if extra <= cap(x.Edges)-len(x.Edges) {
		return
	}
	capacity := len(x.Edges) + extra
	edges := make([]Edge, len(x.Edges), capacity)
	copy(edges, x.Edges)
	x.Edges = edges
	if len(edges) == 0 {
		x.edgeIDs = make(map[uint64]int, capacity)
	}
}

func (e Edge) Key() EdgeKey {
	return EdgeKey{e.Source, e.Target, e.RelationKind, e.Path, e.Span}
}

var edgeSeed = maphash.MakeSeed()

// +spec=The append-only edge table owns identity. A hash selects the first
// slot, never the result. Probe past collisions until the full key matches
// or a vacant slot proves absence. No slots are removed during a build.
// +link=component://docs/resource.md#关系存储
func (g *Graph) edgeSlot(key EdgeKey) (uint64, int, bool) {
	return g.Index.edgeSlot(g.Edges, key)
}

func (x *Index) edgeSlot(edges []Edge, key EdgeKey) (uint64, int, bool) {
	for slot := maphash.Comparable(edgeSeed, key); ; slot++ {
		id, ok := x.edgeIDs[slot]
		if !ok || edges[id].Key() == key {
			return slot, id, ok
		}
	}
}

func (x *Graph) appendEdge(slot uint64, e Edge) {
	x.Edges = append(x.Edges, e)
	x.indexEdge(&x.Result, slot, len(x.Edges)-1)
}

// AddEvidence returns the canonical edge ordinal, or -1 on a budget error.
// +spec=Independent proofs share an edge. Replaying the same proof consumes
// no budget and never registers a second membership or alias.
// +link=component://docs/resource.md#关系存储
func (x *Graph) AddEvidence(key EdgeKey, proof Evidence) int {
	if x.err != nil {
		return -1
	}
	slot, id, exists := x.edgeSlot(key)
	if exists {
		k := proof.Key()
		for _, old := range x.Edges[id].Evidence {
			if old.Key() == k {
				return id
			}
		}
	} else if !x.reserve("Relations", len(x.Edges), 1, x.limits.Relations) {
		return -1
	}
	if !x.reserve("Evidence", x.EvidenceCount, 1, x.limits.Evidence) {
		return -1
	}
	proof.Location = detached(proof.Location)
	if exists {
		e := &x.Edges[id]
		// A fork may share the previous proofs. Sorting must not reorder its source.
		e.Evidence = append(slices.Clip(e.Evidence), proof)
		e.Confidence = e.Confidence.Stronger(proof.Confidence)
		x.EvidenceCount++
		sort.Slice(e.Evidence, func(i, j int) bool {
			return e.Evidence[i].Key().less(e.Evidence[j].Key())
		})
		return id
	}
	id = len(x.Edges)
	x.appendEdge(slot, Edge{
		Edge: key.Source.To(key.Target), RelationKind: key.Kind,
		SourceLocation: SourceLocation{Path: key.Path, Span: key.Span},
		Confidence:     proof.Confidence, Evidence: []Evidence{proof},
	})
	if key.Kind == pkg.Aliases {
		x.recordTypeAlias(id)
	}
	return id
}

// Conflicts retain contradictory unique-target claims at their source site.
// Lower-tier alternatives and organization membership are deliberately excluded.
func (x *Result) Conflicts() []Finding {
	type site struct {
		Source Ref
		Kind   pkg.RelationKind
		Path   string
		Span   Span
	}
	seen := map[site]Ref{}
	reported := map[site]bool{}
	var findings []Finding
	for _, e := range x.Edges {
		if e.Confidence != "exact" || (e.RelationKind != pkg.Uses && e.RelationKind != pkg.Calls && e.RelationKind != pkg.Reads && e.RelationKind != pkg.Writes && e.RelationKind != pkg.UsesType) {
			continue
		}
		k := site{e.Source, e.RelationKind, e.Path, e.Span}
		if target, ok := seen[k]; ok && !reported[k] && !x.sameTarget(target, e.Target) {
			findings = append(findings, Finding{Owner: e.Source, Resolution: pkg.Resolution{Origin: pkg.OriginRepository, Status: pkg.StatusAmbiguous}, Path: e.Path, Span: e.Span, Code: "conflicting_binding", Reference: "multiple exact targets for one occurrence", Relation: string(e.RelationKind)})
			reported[k] = true
		}
		seen[k] = e.Target
	}
	return findings
}

// EdgeID returns the canonical index of a successfully recorded edge.
func (x *Graph) EdgeID(key EdgeKey) (int, bool) {
	_, id, ok := x.edgeSlot(key)
	return id, ok
}
