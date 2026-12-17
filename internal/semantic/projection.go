package semantic

import (
	"context"
	"slices"
)

// Project records canonical dependency evidence and navigation from one
// operation. No adapter or syntax classification runs during publication.
func (g *Graph) Project(ctx context.Context) error {
	x := g.Index
	x.Uses = make(map[string][]Use)
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for _, op := range g.Operations[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			navigation := g.Plan.navigation(path, op)
			u := op.Use
			_, _, at := u.Syntax(f)
			for _, p := range op.Targets {
				e := Edge{Source: SourceRef(path, u.Owner), Target: p.Target, Kind: u.Kind, Path: path, Span: at,
					Evidence: []Evidence{{Basis: p.Basis, Confidence: p.Confidence, Location: p.Location}}}
				x.Add(e)
				if err := x.Err(); err != nil {
					return err
				}
				if !navigation {
					continue
				}
				id := x.edgeIDs[edgeKey{e.Source, e.Target, e.Kind, e.Path, e.Span}]
				if !slices.Contains(u.Edges, id) {
					u.Edges = append(u.Edges, id)
				}
			}
			if navigation {
				x.Uses[path] = append(x.Uses[path], u)
			}
		}
	}
	return nil
}
