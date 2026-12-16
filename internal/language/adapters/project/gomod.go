package project

import (
	"context"
	"path"
	"strconv"
	"strings"

	"github.com/compforge/codegraph/internal/language/adapters/golang"
	"github.com/compforge/codegraph/internal/semantic"
	gts "github.com/odvcencio/gotreesitter"
)

func (x *extraction) gomod(root *gts.Node) {
	for i := 0; i < root.NamedChildCount(); i++ {
		directive := root.NamedChild(i)
		if directive.Type(x.lang) != "module_directive" {
			continue
		}
		for j := 0; j < directive.NamedChildCount(); j++ {
			n := directive.NamedChild(j)
			if n.Type(x.lang) != "module_path" {
				continue
			}
			value := n.Text(x.f.Source)
			ok := true
			if strings.HasPrefix(value, "\"") || strings.HasPrefix(value, "`") {
				var err error
				value, err = strconv.Unquote(value)
				ok = err == nil
			}
			x.f.Manifest.Project = true
			x.value("name", n, value, ok)
		}
	}
	if !x.seen["name"] {
		x.issue(root, "Go module manifest has no module declaration")
	}
}
func (Adapter) Organize(ctx context.Context, scope semantic.BuildScope) (semantic.Organization, error) {
	out := semantic.Organization{Roots: map[string]semantic.Ref{}}
	for _, p := range scope.Names {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		f := scope.Files[p]
		if f.Manifest == nil || f.Manifest.Format != "gomod" || f.Manifest.Name == "" {
			continue
		}
		owner := golang.ModuleEntity(path.Dir(p), f.Manifest.Name)
		out.Entities = append(out.Entities, owner)
		out.Roots[p] = owner.Ref
		out.Edges = append(out.Edges, semantic.Edge{Source: semantic.DocumentRef(p), Target: owner.Ref, Kind: "declares", Confidence: "exact", Basis: "source_manifest", Path: p, Span: f.Manifest.NameSpan})
	}
	return out, nil
}
