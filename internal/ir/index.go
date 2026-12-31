package ir

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// Index contains only lookups derived from Result. Member document lists
// are built on demand and invalidated by new membership edges.
// +link=component://docs/ir/README.md#事实的生命周期
type Index struct {
	topology        *topologyIndex
	Roots           map[string]Ref
	Gitlinks        map[string]Ref
	edgeIDs         map[uint64]int
	EvidenceCount   int
	members         map[Ref]map[string][]Ref
	constructors    map[Ref][]Ref
	memberDocuments MemberDocuments
}

func newIndex(edges int) Index {
	return Index{
		Roots:    make(map[string]Ref),
		Gitlinks: make(map[string]Ref),
		edgeIDs:  make(map[uint64]int, edges),
		members:  make(map[Ref]map[string][]Ref),
	}
}

// Forks rebuild traversal rows and member documents on demand. Sharing
// a mutable row would let a new edge change an earlier batch.
func (x *Index) clone() Index {
	members := make(map[Ref]map[string][]Ref, len(x.members))
	for owner, byName := range x.members {
		members[owner] = cloneMembership(byName)
	}
	return Index{
		Roots: maps.Clone(x.Roots), Gitlinks: maps.Clone(x.Gitlinks),
		edgeIDs: maps.Clone(x.edgeIDs), EvidenceCount: x.EvidenceCount,
		members: members, constructors: cloneMembership(x.constructors),
	}
}

// Membership lists are append-only. Keep existing references shared while
// ensuring a solve can add members without writing into a sibling's storage.
func cloneMembership[K comparable](src map[K][]Ref) map[K][]Ref {
	dst := maps.Clone(src)
	for k, refs := range dst {
		dst[k] = slices.Clip(refs)
	}
	return dst
}

// +spec=Rebuild lookups in edge order without replaying proofs or changing
// semantic facts. Publish the index only after the entire scan succeeds.
// +link=component://docs/ir/README.md#恢复依赖分析
func (r *Result) buildIndex(ctx context.Context) (Index, error) {
	x := newIndex(len(r.Edges))
	for path, f := range r.Files {
		if err := ctx.Err(); err != nil {
			return Index{}, err
		}
		x.indexDocument(path, f.Gitlink)
	}
	for id := range r.Edges {
		if err := ctx.Err(); err != nil {
			return Index{}, err
		}
		slot, _, exists := x.edgeSlot(r.Edges, r.Edges[id].Key())
		if exists {
			return Index{}, fmt.Errorf("duplicate edge %d", id)
		}
		x.indexEdge(r, slot, id)
	}
	if err := ctx.Err(); err != nil {
		return Index{}, err
	}
	return x, nil
}

func (x *Index) indexDocument(path, gitlink string) {
	if gitlink != "" {
		x.Gitlinks[path] = DocumentRef(path)
	}
}

func (x *Index) indexEdge(r *Result, slot uint64, id int) {
	e := &r.Edges[id]
	x.edgeIDs[slot] = id
	if x.topology != nil {
		x.topology.add(e, id)
	}
	x.EvidenceCount += len(e.Evidence)
	switch e.RelationKind {
	case pkg.InNamespace:
		x.Roots[e.Path] = e.Target
	case pkg.Contains:
		x.indexMembership(e, r.Nodes[e.Target])
	}
}

func (x *Index) indexMembership(e *Edge, member Node) {
	name := member.Name
	if x.members[e.Source] == nil {
		x.members[e.Source] = map[string][]Ref{}
	}
	for _, ref := range x.members[e.Source][name] {
		if ref == e.Target {
			return
		}
	}
	x.members[e.Source][name] = append(x.members[e.Source][name], e.Target)
	x.memberDocuments = nil
	// +spec=Fresh and resumed call resolution derive constructor targets
	// from direct membership, independently of the constructor's spelling.
	// +link=component://docs/frontend/typescript.md#构造器
	if member.NodeKind == pkg.Constructor && e.Source.IsDeclaration() {
		if x.constructors == nil {
			x.constructors = make(map[Ref][]Ref)
		}
		x.constructors[e.Source] = append(x.constructors[e.Source], e.Target)
	}
}

// Constructors lists source implementations declared directly by the class.
func (x *Index) Constructors(class Ref) []Ref { return x.constructors[class] }
