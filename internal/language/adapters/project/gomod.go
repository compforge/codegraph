package project

import (
	"context"
	"path"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters/golang"
)

func (x *extraction) gomod() error {
	f, err := modfile.ParseLax(x.f.Path, x.f.Source, nil)
	if err != nil {
		return err
	}
	if f.Module == nil {
		x.issue(ir.Span{End: len(x.f.Source)}, "Go module manifest has no module declaration")
		return nil
	}
	start, end := f.Module.Syntax.Span()
	source := string(x.f.Source[start.Byte:end.Byte])
	at := start.Byte + len("module")
	at += len(source[len("module"):]) - len(strings.TrimLeft(source[len("module"):], " \t"))
	x.f.Manifest.Project = true
	x.value("name", ir.Span{Start: at, End: end.Byte}, f.Module.Mod.Path, true)
	return nil
}

func (Adapter) Organize(ctx context.Context, scope ir.BuildScope) (ir.Organization, error) {
	out := ir.Organization{Roots: map[string]ir.Ref{}}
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
		out.Edges = append(out.Edges, ir.Edge{Source: ir.DocumentRef(p), Target: owner.Ref, Kind: "declares", Confidence: "exact", Basis: "source_manifest", Path: p, Span: f.Manifest.NameSpan})
	}
	return out, nil
}
