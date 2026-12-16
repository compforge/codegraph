package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

func (r Rules) calls(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	files := g.Scope.Files
	ns := &NamespaceIndex{g.Index, r.Policy}
	for _, path := range paths {
		f := files[path]
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			proofs, err := resolveCallTargets(ctx, f, call, g, site, ns, g.Remaining(limit))
			if err != nil {
				return err
			}
			if len(proofs) == 0 && !call.Blocked {
				proofs = g.Callables[semantic.SourceLocation{Path: path, Span: call.NameSpan}].Proofs()
			}
			if len(proofs) > 0 {
				if err := g.BindCall(site, limit, proofs...); err != nil {
					return err
				}
				continue
			}

			site.Gap = "unresolved_call"
			// A shadowing local may hold a proven callable. Classify an
			// unknown local value only after checking callable evidence.
			_, state := f.Local(semantic.Reference{Name: call.Name, Span: call.NameSpan, Kind: semantic.CallTargetUse})
			if !call.Imported && (call.Blocked || call.Receiver != "" || state == semantic.Shadowed) {
				site.Gap = "dynamic_call"
			}
		}
	}
	return nil
}
