package codegraph

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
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

// DocumentExpansion describes exploration within one snapshot. BetweenSeeds
// defaults to two hops. Direct policies allow one. Uses includes every direct semantic dependency.
// Empty SourceKinds accepts
// semantic dependencies and resolved file imports. Only continuous symbol
// paths can bridge seeds. Each candidate may be parsed during exploration.
type DocumentExpansion struct {
	Policy      ExpansionPolicy
	Candidates  []Document
	SourceKinds []RelationKind
	MaxHops     int
	// MaxAdded caps distinct non-seed documents in the final build. Zero adds
	// no limit beyond Options. Candidate exploration still uses the full input.
	MaxAdded int
}

// LocalReport separates exploratory coverage and diagnostics from the final
// publication. Added lists non-seed paths selected for the final build.
type LocalReport struct {
	BuildReport
	Exploration *BuildReport `json:"exploration,omitempty"`
	Added       []string     `json:"added,omitempty"`
	// Omitted lists eligible paths left out by MaxAdded, not unrelated candidates.
	Omitted []string `json:"omitted,omitempty"`
}

// BuildLocal builds from seeds plus evidence-backed additions. The caller owns
// candidate discovery and source access. Both phases obey Options independently.
// +spec=Candidate relationships guide material selection only. Publish bindings from the final input set.
// +link=component://docs/build.md
func BuildLocal(ctx context.Context, snapshot string, seeds []Document, expand DocumentExpansion, opts Options) (*Graph, LocalReport, error) {
	var report LocalReport
	if err := expand.normalize(opts); err != nil {
		return nil, report, err
	}
	seedIDs := make(map[string]bool, len(seeds))
	for _, d := range seeds {
		seedIDs[d.ID()] = true
	}
	if expand.Policy == SeedsOnly || len(expand.Candidates) == 0 || len(seedIDs) == 0 || (expand.Policy == BetweenSeeds && (len(seedIDs) < 2 || expand.MaxHops == 1)) {
		g, r, err := Build(ctx, snapshot, seeds, opts)
		return g, LocalReport{BuildReport: r}, err
	}

	all := slices.Concat(seeds, expand.Candidates)
	// Keep the catalog stable when narrowing the inputs. Only extraction facts
	// can be shared; name resolution depends on the selected documents.
	if opts.TagLookup == nil {
		opts.TagLookup = SnapshotTagLookup(all)
	}
	if opts.ExtractionCache == nil {
		cache, err := NewExtractionCache(opts.MaxDocuments, opts.MaxSourceBytes)
		if err != nil {
			return nil, report, err
		}
		opts.ExtractionCache = cache
	}
	exploration, r, err := Build(ctx, snapshot, all, opts)
	report.Exploration = &r
	if err != nil {
		return nil, report, fmt.Errorf("explore documents: %w", err)
	}
	paths, err := exploration.expansionPaths(ctx, seedIDs, expand)
	if err != nil {
		return nil, report, fmt.Errorf("select documents: %w", err)
	}
	report.Added, report.Omitted = selectExpansion(paths, expand.MaxAdded)
	byPath := make(map[string]Document, len(expand.Candidates))
	for _, d := range expand.Candidates {
		byPath[d.Path] = d
	}
	selected := slices.Clone(seeds)
	for _, name := range report.Added {
		selected = append(selected, byPath[name])
	}
	if len(selected) == len(all) {
		report.BuildReport = exploration.Report()
		return exploration, report, nil
	}
	g, final, err := Build(ctx, snapshot, selected, opts)
	report.BuildReport = final
	return g, report, err
}

func (expand *DocumentExpansion) normalize(opts Options) error {
	if expand.MaxAdded < 0 {
		return fmt.Errorf("document expansion: negative MaxAdded")
	}
	switch expand.Policy {
	case SeedsOnly:
		return nil
	case BetweenSeeds:
		if expand.MaxHops == 0 {
			expand.MaxHops = 2
		}
		if expand.MaxHops < 1 {
			return fmt.Errorf("between seeds: negative hop limit")
		}
	case DirectDependencies, DirectDependents:
		if expand.MaxHops != 0 && expand.MaxHops != 1 {
			return fmt.Errorf("%s requires a single hop", expand.Policy)
		}
	default:
		return fmt.Errorf("unknown document expansion policy %q", expand.Policy)
	}
	for _, kind := range expand.SourceKinds {
		if kind == DependsOn || kind != Imports && !kind.IsDependency() {
			return fmt.Errorf("document expansion: %q is not a dependency", kind)
		}
	}
	if !opts.Admission.selectionPolicy().Permits(DocumentNodeKind) {
		return fmt.Errorf("document expansion requires Document nodes")
	}
	return nil
}

type expansionPath struct {
	files      []string
	hops       int
	confidence Confidence
}

// +spec=Admit every missing document of a dependency path together. Seeds and shared documents never consume extra slots.
// +link=component://docs/build.md
func selectExpansion(paths []expansionPath, limit int) (added, omitted []string) {
	selected := map[string]bool{}
	if limit > 0 {
		slices.SortFunc(paths, func(a, b expansionPath) int {
			if a.hops != b.hops {
				return cmp.Compare(a.hops, b.hops)
			}
			if a.confidence != b.confidence {
				if a.confidence.AtLeast(b.confidence) {
					return -1
				}
				return 1
			}
			return slices.Compare(a.files, b.files)
		})
	}
	for _, p := range paths {
		missing := 0
		for _, file := range p.files {
			if !selected[file] {
				missing++
			}
		}
		fits := limit == 0 || len(added)+missing <= limit
		for _, file := range p.files {
			if selected[file] {
				continue
			}
			selected[file] = fits
			if fits {
				added = append(added, file)
			}
		}
	}
	for file, keep := range selected {
		if !keep {
			omitted = append(omitted, file)
		}
	}
	slices.Sort(added)
	slices.Sort(omitted)
	return added, omitted
}

// +spec=Only eligible dependencies crossing the seed boundary count toward the exploration budget. A bridge must follow the same intermediate declaration.
// +link=component://docs/build.md
func (g *Graph) expansionPaths(ctx context.Context, seeds map[string]bool, expand DocumentExpansion) ([]expansionPath, error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	if expand.MaxHops > g.limits.Hops {
		return nil, fmt.Errorf("document expansion hops: %w", ErrQueryBudget)
	}
	accepts := func(kind RelationKind) bool {
		return matchesRelation(kind, expand.SourceKinds)
	}
	var paths []expansionPath
	var used int64
	record := func(files []string, proof []Relation) error {
		if len(paths) >= g.limits.Rows {
			return fmt.Errorf("document expansion paths: %w", ErrQueryBudget)
		}
		data, err := json.Marshal(proof)
		if err != nil {
			return err
		}
		used += int64(len(data)) + 1
		if used > g.limits.Bytes {
			return fmt.Errorf("document expansion bytes: %w", ErrQueryBudget)
		}
		confidence := Exact
		for _, r := range proof {
			confidence = confidence.Weaker(r.Confidence)
		}
		paths = append(paths, expansionPath{files: files, hops: len(proof), confidence: confidence})
		return nil
	}

	// Document edges provide the first hop. Only bridge selection needs an
	// index of the original subsequent steps, including within-file calls.
	next := map[string][]string{}
	if expand.Policy == BetweenSeeds {
		for id, r := range g.relations {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if r.Kind.IsDependency() && accepts(r.Kind) {
				next[r.Source] = append(next[r.Source], id)
			}
		}
	}
	var bridge func(string, []Relation) error
	bridge = func(start string, proof []Relation) error {
		current := proof[len(proof)-1].Target
		if g.levels.symbols.nodes[current] == "" {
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
			if len(proof)+1 >= expand.MaxHops || slices.ContainsFunc(proof, func(step Relation) bool { return step.Target == r.Target }) {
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
		for edge, ids := range edges {
			if edge.kind != DocumentDependsOn {
				continue
			}
			seed, candidate := source, edge.target
			if expand.Policy == DirectDependents {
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
				if expand.Policy == BetweenSeeds {
					if err := bridge(seed, []Relation{r}); err != nil {
						return nil, err
					}
				} else if err := record([]string{g.nodes[candidate].Path}, []Relation{r}); err != nil {
					return nil, err
				}
			}
		}
	}
	return paths, ctx.Err()
}
