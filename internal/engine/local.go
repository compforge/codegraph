package engine

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

type ExpansionPolicy = graph.ExpansionPolicy

const (
	SeedsOnly          = graph.SeedsOnly
	BetweenSeeds       = graph.BetweenSeeds
	DirectDependencies = graph.DirectDependencies
	DirectDependents   = graph.DirectDependents
)

// DocumentExpansion describes exploration within one snapshot. BetweenSeeds
// defaults to two hops. Direct policies allow one. Uses includes every direct semantic dependency.
// Empty SourceKinds accepts
// semantic dependencies and resolved file imports. Only continuous symbol
// paths can bridge seeds. Each candidate may be parsed during exploration.
type DocumentExpansion struct {
	Policy      ExpansionPolicy
	Candidates  []Document
	SourceKinds []pkg.RelationKind
	MaxHops     int
	// MaxAdded caps distinct non-seed documents in the final build. Zero adds
	// no limit beyond Options. Candidate exploration still uses the full input.
	MaxAdded int
}

// AnalyzeLocal builds from seeds plus evidence-backed additions. The caller owns
// candidate discovery and source access. Both phases obey Options independently.
// +spec=Candidate relationships guide material selection only. Publish bindings from the final input set.
// +link=component://docs/analysis.md
func AnalyzeLocal(ctx context.Context, snapshot string, seeds []Document, expand DocumentExpansion, opts Options) (*graph.Graph, analysis.LocalReport, error) {
	var report analysis.LocalReport
	if err := expand.normalize(opts); err != nil {
		return nil, report, err
	}
	seedIDs := make(map[string]bool, len(seeds))
	for _, d := range seeds {
		seedIDs[d.ID()] = true
	}
	if expand.Policy == SeedsOnly || len(expand.Candidates) == 0 || len(seedIDs) == 0 || (expand.Policy == BetweenSeeds && (len(seedIDs) < 2 || expand.MaxHops == 1)) {
		g, r, err := Analyze(ctx, snapshot, seeds, opts)
		return g, analysis.LocalReport{GraphReport: r}, err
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
	exploration, r, err := Analyze(ctx, snapshot, all, opts)
	report.Exploration = &r
	if err != nil {
		return nil, report, fmt.Errorf("explore documents: %w", err)
	}
	paths, err := graph.ExpansionPaths(ctx, exploration, seedIDs, expand.Policy, expand.SourceKinds, expand.MaxHops)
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
		report.GraphReport = exploration.Report()
		return exploration, report, nil
	}
	g, final, err := Analyze(ctx, snapshot, selected, opts)
	report.GraphReport = final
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
		if kind == pkg.DependsOn || kind != pkg.Imports && !kind.IsDependency() {
			return fmt.Errorf("document expansion: %q is not a dependency", kind)
		}
	}
	if !opts.Admission.selectionPolicy().Permits(pkg.DocumentNodeKind) {
		return fmt.Errorf("document expansion requires Document nodes")
	}
	return nil
}

// +spec=Admit every missing document of a dependency path together. Seeds and shared documents never consume extra slots.
// +link=component://docs/analysis.md
func selectExpansion(paths []graph.ExpansionPath, limit int) (added, omitted []string) {
	selected := map[string]bool{}
	if limit > 0 {
		slices.SortFunc(paths, func(a, b graph.ExpansionPath) int {
			if a.Hops != b.Hops {
				return cmp.Compare(a.Hops, b.Hops)
			}
			if a.Confidence != b.Confidence {
				if a.Confidence.AtLeast(b.Confidence) {
					return -1
				}
				return 1
			}
			return slices.Compare(a.Files, b.Files)
		})
	}
	for _, p := range paths {
		missing := 0
		for _, file := range p.Files {
			if !selected[file] {
				missing++
			}
		}
		fits := limit == 0 || len(added)+missing <= limit
		for _, file := range p.Files {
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
