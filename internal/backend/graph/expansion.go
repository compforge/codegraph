package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg"
)

// ExpansionPolicy selects additional materials from a bounded, caller-supplied
// candidate set. Direction follows dependencies, e.g. caller -> callee.
type ExpansionPolicy string

const (
	SeedsOnly          ExpansionPolicy = ""
	BetweenSeeds       ExpansionPolicy = "between_seeds"
	DirectDependencies ExpansionPolicy = "direct_dependencies"
	DirectDependents   ExpansionPolicy = "direct_dependents"
)

// ExpansionPath describes the intermediate files and strength of a single proof.
type ExpansionPath struct {
	Files      []string
	Hops       int
	Confidence pkg.Confidence
}

// +spec=Only eligible dependencies crossing the seed boundary count toward the exploration budget. A bridge must follow the same intermediate declaration.
// +link=component://docs/analysis.md
func ExpansionPaths(ctx context.Context, g *Graph, seeds map[string]bool, policy ExpansionPolicy, kinds []pkg.RelationKind, maxHops int) ([]ExpansionPath, error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	if maxHops > g.limits.Hops {
		return nil, fmt.Errorf("document expansion hops: %w", graphstore.ErrBudget)
	}
	accepts := func(kind pkg.RelationKind) bool {
		return matchesRelation(kind, kinds)
	}
	var paths []ExpansionPath
	var used int64
	record := func(files []string, proof []pkg.Relation) error {
		if len(paths) >= g.limits.Rows {
			return fmt.Errorf("document expansion paths: %w", graphstore.ErrBudget)
		}
		data, err := json.Marshal(proof)
		if err != nil {
			return err
		}
		used += int64(len(data)) + 1
		if used > g.limits.Bytes {
			return fmt.Errorf("document expansion bytes: %w", graphstore.ErrBudget)
		}
		confidence := pkg.Exact
		for _, r := range proof {
			confidence = confidence.Weaker(r.Confidence)
		}
		paths = append(paths, ExpansionPath{Files: files, Hops: len(proof), Confidence: confidence})
		return nil
	}

	// Document edges provide the first hop. Only bridge selection needs an
	// index of the original subsequent steps, including within-file calls.
	next := map[string][]string{}
	if policy == BetweenSeeds {
		for id, r := range g.relations {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if r.Kind.IsDependency() && accepts(r.Kind) {
				next[r.Source] = append(next[r.Source], id)
			}
		}
	}
	var bridge func(string, []pkg.Relation) error
	bridge = func(start string, proof []pkg.Relation) error {
		current := proof[len(proof)-1].Target
		if g.levels.symbols[current] == "" {
			return nil
		}
		for _, id := range next[current] {
			if err := ctx.Err(); err != nil {
				return err
			}
			r := g.relations[id].Relation(id)
			target := g.documentEndpoint(r.Target)
			if seeds[target] {
				if target == start {
					continue
				}
				files := make([]string, 0, len(proof))
				for _, step := range proof {
					files = append(files, g.nodes[step.Target].Location.Path)
				}
				slices.Sort(files)
				if err := record(slices.Compact(files), append(proof, r)); err != nil {
					return err
				}
				continue
			}
			if len(proof)+1 >= maxHops || slices.ContainsFunc(proof, func(step pkg.Relation) bool { return step.Target == r.Target }) {
				continue
			}
			if err := bridge(start, append(proof, r)); err != nil {
				return err
			}
		}
		return nil
	}

	for source, edges := range g.levels.documents.outgoing {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for target, ids := range edges {
			seed, candidate := source, target
			if policy == DirectDependents {
				seed, candidate = candidate, seed
			}
			if !seeds[seed] || seeds[candidate] {
				continue
			}
			for _, id := range ids {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				r := g.relations[id].Relation(id)
				if !accepts(r.Kind) {
					continue
				}
				if policy == BetweenSeeds {
					if err := bridge(seed, []pkg.Relation{r}); err != nil {
						return nil, err
					}
				} else if err := record([]string{g.nodes[candidate].Path}, []pkg.Relation{r}); err != nil {
					return nil, err
				}
			}
		}
	}
	return paths, ctx.Err()
}
