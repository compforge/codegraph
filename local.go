package codegraph

import (
	"cmp"
	"context"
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
// defaults to two hops. Direct policies allow one. Empty SourceKinds accepts
// all semantic dependencies. Each candidate may be parsed during exploration.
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
		if !kind.IsDependency() {
			return fmt.Errorf("document expansion: %q is not a dependency", kind)
		}
	}
	if !permits(opts.Admission, DocumentNodeKind) {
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

func (g *Graph) expansionPaths(ctx context.Context, seeds map[string]bool, expand DocumentExpansion) ([]expansionPath, error) {
	seedIDs := make([]string, 0, len(seeds))
	for id := range seeds {
		if g.levels.documents.nodes[id] != "" {
			seedIDs = append(seedIDs, id)
		}
	}
	var view *DocumentGraph
	var err error
	if expand.Policy == BetweenSeeds {
		view, err = g.DocumentGraph(ctx, ProjectionOptions{
			Endpoints: seedIDs, SourceKinds: expand.SourceKinds, MaxHops: expand.MaxHops,
		})
	} else {
		direction := Dependencies
		if expand.Policy == DirectDependents {
			direction = Dependents
		}
		view, err = g.DocumentNeighborhood(ctx, NeighborhoodOptions{
			Seeds: seedIDs, Direction: direction, SourceKinds: expand.SourceKinds,
		})
	}
	if err != nil {
		return nil, err
	}
	var paths []expansionPath
	for _, edge := range view.Edges {
		if edge.Kind != DocumentDependsOn {
			continue
		}
		for _, proof := range edge.Paths {
			var files []string
			switch expand.Policy {
			case BetweenSeeds:
				// Only declarations can be intermediate steps. Their locations
				// identify their files even across multiple calls within one file.
				for _, r := range proof[1:] {
					files = append(files, g.nodes[r.Source].Location.Path)
				}
				slices.Sort(files)
				files = slices.Compact(files)
			case DirectDependencies:
				if seeds[edge.Source] && !seeds[edge.Target] {
					files = []string{g.nodes[edge.Target].Path}
				}
			case DirectDependents:
				if seeds[edge.Target] && !seeds[edge.Source] {
					files = []string{g.nodes[edge.Source].Path}
				}
			}
			if len(files) == 0 {
				continue
			}
			confidence := Exact
			for _, r := range proof {
				confidence = confidence.Weaker(r.Confidence)
			}
			paths = append(paths, expansionPath{files: files, hops: len(proof), confidence: confidence})
		}
	}
	return paths, nil
}
