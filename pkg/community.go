package pkg

// CommunityLink connects two selected IDs. Direction and multiplicity are
// discarded for discovery only. Keep the original relations for evidence.
type CommunityLink struct{ Source, Target string }

// CommunityAlgorithm selects a built-in discovery algorithm and holds
// only its own parameters. The zero CommunityOptions uses Leiden.
type CommunityAlgorithm interface {
	communityAlgorithm()
}

// Leiden finds disjoint vertex communities on the unweighted projection.
type Leiden struct{}

// LinkCommunities partitions links by single linkage. The endpoints of
// links in different communities can have multiple memberships.
type LinkCommunities struct {
	// MinSimilarity is the inclusive Jaccard threshold. Zero selects 0.5.
	// Explicit values must be in (0, 1].
	MinSimilarity float64
}

func (Leiden) communityAlgorithm()          {}
func (LinkCommunities) communityAlgorithm() {}

// Community includes each undirected internal pair once. BoundaryEdges counts
// the pairs with one endpoint outside this community.
type Community struct {
	Members        []string
	Representative string
	InternalEdges  int
	BoundaryEdges  int

	// AssignedLinks contains the pairs assigned to this link community,
	// in canonical endpoint order. It is nil for vertex partitions.
	AssignedLinks []CommunityLink `json:",omitempty"`
}

// CommunityOptions affects only discovery on the selected projection.
type CommunityOptions struct {
	Algorithm CommunityAlgorithm
	Policy    CommunityPolicy
}

// CommunityPolicy constrains the result of discovery.
type CommunityPolicy struct {
	// MaxMemberships bounds the number of communities per node. Zero
	// leaves overlap unrestricted. A disjoint partition already meets
	// every positive limit.
	MaxMemberships int

	// Nets guide moves in a disjoint partition toward fewer communities per set.
	// Sets may overlap. Repeated IDs within a set and unselected IDs are ignored.
	Nets [][]string

	// AllowMove can veto a proposed refinement. The destination contains
	// its current members in ID order, excluding the moving ID. It does
	// not constrain the initial partition. Link communities reject both
	// Nets and AllowMove because membership has no unique source.
	AllowMove func(id string, destination []string) bool
}

// CommunityResult is a cover of the selected IDs. With a policy, the costs
// sum (communities touched - 1) over nonempty nets before and after refinement.
type CommunityResult struct {
	Communities             []Community
	InitialConnectivityCost int
	ConnectivityCost        int
}

// Memberships indexes each node by all of its positions in Communities.
// Positions are local to this result. Representatives need not be unique.
func (r CommunityResult) Memberships() map[string][]int {
	out := make(map[string][]int)
	for i, c := range r.Communities {
		for _, id := range c.Members {
			out[id] = append(out[id], i)
		}
	}
	return out
}
