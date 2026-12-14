package pkg

// CommunityLink connects two selected IDs. Direction and multiplicity are
// discarded for discovery only. Keep the original relations for evidence.
type CommunityLink struct{ Source, Target string }

// Community includes each undirected internal pair once. BoundaryEdges counts
// the pairs with one endpoint outside this community.
type Community struct {
	Members        []string
	Representative string
	InternalEdges  int
	BoundaryEdges  int
}
