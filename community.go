package codegraph

import (
	"context"
	"iter"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/community"
	"github.com/compforge/codegraph/pkg"
)

type Community = pkg.Community
type CommunityLink = pkg.CommunityLink
type CommunityAlgorithm = pkg.CommunityAlgorithm
type CommunityOptions = pkg.CommunityOptions
type CommunityResult = pkg.CommunityResult
type Leiden = pkg.Leiden
type LinkCommunities = pkg.LinkCommunities
type CommunityPolicy = pkg.CommunityPolicy

// DiscoverCommunities runs Leiden on the subgraph induced by ids.
// The caller assigns base weights. Repeated pairs keep the strongest effective weight.
// Members are sorted. The representative has the highest internal
// weighted degree, with ties resolved by ID. Singletons have no representative.
// +spec=Each selected ID occurs once, including isolates. Reverse and repeated links contribute only one undirected pair.
// +link=component://docs/backend/query.md
func DiscoverCommunities(ctx context.Context, ids []string, links []CommunityLink) ([]Community, error) {
	p, err := DiscoverCommunitiesWithOptions(ctx, ids, links, CommunityOptions{})
	return p.Communities, err
}

// DiscoverCommunitiesWithOptions selects a discovery algorithm. Zero options
// preserve the disjoint Leiden result. LinkCommunities partitions links instead.
// +spec=Each selected pair is assigned to one link community. Each endpoint belongs to every community of its incident links. Isolates remain singletons.
// +link=component://docs/backend/query.md
func DiscoverCommunitiesWithOptions(ctx context.Context, ids []string, links []CommunityLink, opts CommunityOptions) (CommunityResult, error) {
	return community.Discover(ctx, ids, links, opts)
}

// ContractCommunities returns sorted group IDs and the weighted links between
// them. Each selected node has one owner. Unmapped endpoints and internal
// links are omitted. Groups with no external links remain in the ID list.
// +spec=Take the strongest effective weight per original undirected pair,
// then sum distinct pairs between groups. The result needs no further discount.
// +link=component://docs/backend/query.md
func ContractCommunities(ctx context.Context, owner map[string]string, links []CommunityLink) ([]string, []CommunityLink, error) {
	return community.Contract(ctx, owner, links)
}

// DirectoryLevels yields cuts of the directory tree, starting at the selected
// snapshot-relative directory paths. Each cut maps original paths to ancestors.
// Lift the deepest paths first so shallow siblings remain available to join.
// The last cut maps every directory to ".".
func DirectoryLevels(dirs []string) iter.Seq[map[string]string] {
	return func(yield func(map[string]string) bool) {
		cut := make(map[string]string, len(dirs))
		for _, d := range dirs {
			cut[d] = d
		}
		for len(cut) > 0 {
			depth := 0
			for _, p := range cut {
				if p != "." {
					depth = max(depth, 1+strings.Count(p, "/"))
				}
			}
			if !yield(cut) || depth == 0 {
				return
			}
			next := make(map[string]string, len(cut))
			for d, p := range cut {
				if p != "." && 1+strings.Count(p, "/") == depth {
					p = path.Dir(p)
				}
				next[d] = p
			}
			cut = next
		}
	}
}
