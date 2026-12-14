package community

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// Contract folds the simple projection into a caller-selected partition.
func Contract(ctx context.Context, owner map[string]string, links []pkg.CommunityLink) ([]string, []pkg.CommunityLink, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	nodes := slices.Sorted(maps.Keys(owner))
	g, err := project(ctx, nodes, links)
	if err != nil {
		return nil, nil, err
	}

	// Sum in canonical node order so that input order and map iteration
	// cannot change a floating-point total.
	totals := make(map[string]map[string]float64)
	for i, row := range g.adj {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		for _, j := range row {
			if i >= int(j) {
				continue
			}
			a, b := owner[nodes[i]], owner[nodes[j]]
			if a == b {
				continue
			}
			if a > b {
				a, b = b, a
			}
			if totals[a] == nil {
				totals[a] = map[string]float64{}
			}
			totals[a][b] += g.weight(i, j)
			if math.IsInf(totals[a][b], 1) {
				return nil, nil, fmt.Errorf("community link %q-%q: weight sum overflows float64", a, b)
			}
		}
	}
	ids := slices.Compact(slices.Sorted(maps.Values(owner)))
	var out []pkg.CommunityLink
	for _, a := range ids {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		for _, b := range slices.Sorted(maps.Keys(totals[a])) {
			out = append(out, pkg.CommunityLink{Source: a, Target: b, Weight: totals[a][b]})
		}
	}
	return ids, out, nil
}
