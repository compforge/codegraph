package ecmascript

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/inference"
	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Environment exposes only names visible to this document. Member tables
// and the declaration grammar stay in the adapter.
// +link=component://docs/frontend/typescript.md#声明环境
func Environment(f ir.Facts, d *pkg.TypeScriptDeclarations) module.Environment {
	env := module.Environment{Manifest: "package.json", Builtin: builtin}
	if d == nil || (f.Language != "typescript" && f.Language != "tsx") {
		return env
	}
	env.Globals, env.Modules = d.Globals, d.Modules
	return env
}

// Keep an external constructor's instance model without manufacturing
// a repository edge. The shared hierarchy propagates its opaque ID.
func heritage(rules module.Rules) extension.PassFunc {
	return func(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
		for _, path := range paths {
			if g.Scope.Resolution.Owner(path).TypeScriptDeclarations != nil {
				if err := ctx.Err(); err != nil {
					return err
				}
				recordDeclarationBases(g, g.Scope.Files[path])
			}
		}
		return rules.Heritage(ctx, g, paths, limit)
	}
}

func recordDeclarationBases(g *ir.Graph, f ir.Facts) {
	for _, h := range f.TypeRelations {
		if h.Kind != "extends" || h.Blocked || h.Owner < 0 || f.Declarations[h.Owner].Kind != "class" {
			continue
		}
		b := module.ExternalValue(g.Scope.Resolution, f, h.Name, h.Module, h.Span)
		id := declarationType(b.Construct).DeclarationID()
		if id == "" {
			continue
		}
		if g.Preparation.DeclarationBases == nil {
			g.Preparation.DeclarationBases = map[ir.Ref]string{}
		}
		g.Preparation.DeclarationBases[ir.DeclarationRef(f.Path, h.Owner)] = id
	}
}

// +spec=The checker can select a declaration directly. When only a
// receiver is available, local members shadow all library evidence.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func memberLookup(g *ir.Graph, local inference.MemberRule) inference.MemberRule {
	return func(t ir.Type, name string) (ir.Selection, error) {
		s, err := local(t, name)
		if err != nil || len(s.Members) != 0 || !t.AllowsMember(name) {
			return s, err
		}
		if id := g.Preparation.DeclarationBases[t.Symbol.Anchor]; id != "" && len(t.Layers) == 0 {
			shape := g.Scope.Resolution.Owner(t.Symbol.Anchor.Path).TypeScriptDeclarations.Types[id]
			_, method := shape.Methods[name]
			_, property := shape.Properties[name]
			_, optional := shape.OptionalProperties[name]
			if method || property || optional {
				s.MemberOrigin = pkg.OriginExternal
				s.ExternalProperty = !method
				_, callable := shape.Parameters[name]
				s.ExternalCallable = method || optional && callable
			}
			return s, nil
		}
		key := string(t.Intrinsic)
		if len(t.Layers) > 0 {
			if t.Layers[0] != ir.ArrayLayer {
				return s, nil
			}
			key = "?[]"
		}
		if method, ok := standard().members[key][name]; ok {
			s.MemberOrigin = pkg.OriginBuiltin
			s.ExternalCallable = method
			s.ExternalProperty = !method
		}
		return s, nil
	}
}
