// Package graph describes read-only views over existing data.
// Keys belong to a view and need not be externally reproducible IDs.
package graph

import (
	"iter"

	"github.com/compforge/codegraph/pkg/identity"
)

// Node supplies its own key. A graph may also assign keys by position,
// without storing an ID in each object.
type Node[K comparable] = identity.Keyed[K]

// Edge exposes endpoints to algorithms that need them. The endpoints alone
// do not identify an edge: two calls at different sites can share both.
type Edge[K comparable] interface {
	SourceKey() K
	TargetKey() K
}

// Graph enumerates node keys (including isolates) and incident edges.
// Both directions retain the original orientation and all parallel edges.
// Unknown keys yield no edges. Ordering and lookup cost depend on the view.
// Finish iteration before modifying or releasing its backing data.
type Graph[K comparable, E any] interface {
	Nodes() iter.Seq[K]
	Outgoing(K) iter.Seq[E]
	Incoming(K) iter.Seq[E]
}
