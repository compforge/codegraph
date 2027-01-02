// Package collector reclaims semantic graph data after its last reader.
// +link=component://docs/collector.md
package collector

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// CollectDocument runs after the compiler commits a document's results.
// +spec=Reaching definitions certify that lowering consumed the structured
// input. Guard CFGs, return operands and summaries have independent readers.
// +link=component://docs/collector.md
func CollectDocument(g *ir.Graph, path string) {
	if _, solved := g.Reaching[path]; solved {
		g.ReleaseStructuredFlow(path)
	}
}

// Collect consumes a private solution after reporting and scheduling. Only
// publication may read it afterwards. Discard the solution on cancellation.
// +spec=Navigation roots include unresolved sites, even without target edges.
// +link=component://docs/collector.md
func Collect(ctx context.Context, result *ir.Result, permits func(pkg.NodeKind) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	result.ReleaseAnalysis()
	for path, file := range result.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		sites := result.Occurrences[path]
		kept := sites[:0]
		var calls, references, heritage, resources int
		for _, site := range sites {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !permits(site.Kind.OccurrenceKind()) {
				continue
			}
			kept = append(kept, site)
			// The published role can change. The original form determines
			// which syntax table owns the ordinal.
			end := site.Ordinal + 1
			switch site.ID(path).Kind {
			case ir.SiteCall:
				calls = max(calls, end)
			case ir.SiteReference:
				references = max(references, end)
			case ir.SiteHeritage:
				heritage = max(heritage, end)
			case ir.SiteResource:
				resources = max(resources, end)
			}
		}
		if len(kept) == 0 {
			delete(result.Occurrences, path)
		} else if len(kept) < len(sites) {
			clear(sites[len(kept):])
			result.Occurrences[path] = kept
		}
		file.DeclarationGroups = nil
		file.Calls = prefix(file.Calls, calls)
		file.References = prefix(file.References, references)
		file.TypeRelations = prefix(file.TypeRelations, heritage)
		file.ResourceReferences = prefix(file.ResourceReferences, resources)
		result.Files[path] = file
	}
	return ctx.Err()
}

// Syntax arrays may be shared with the next batch. Drop unused arrays and
// bound EmitIndex copies without clearing borrowed rows or renumbering sites.
func prefix[T any](rows []T, end int) []T {
	if end == 0 {
		return nil
	}
	return rows[:end:end]
}
