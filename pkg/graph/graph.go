// Package graph describes read-only views over existing data.
// Keys belong to a view and need not be externally reproducible IDs.
package graph

import "iter"

// Endpoints is sufficient for traversal, including projections and control
// flow graphs that do not track semantic progress.
type Endpoints[K comparable] interface {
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
