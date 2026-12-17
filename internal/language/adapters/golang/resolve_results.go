package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

func goCallResultTypes(ctx context.Context, f semantic.Facts, result *GoType, files map[string]semantic.Facts, methods *methodIndex, limit int) (semantic.TypeSet, error) {
	var out semantic.TypeSet
	seen := map[Ref]bool{}
	var signature func(semantic.Facts, *GoType) error
	declaration := func(target Ref) error {
		if seen[target] {
			return nil
		}
		seen[target] = true
		if sig, ok := methods.graph.Signatures[target]; ok {
			if result.Result < len(sig.Results) && sig.Results[result.Result].Structural.Shape != nil {
				out = append(out, sig.Results[result.Result])
			}
			return nil
		}
		owner := files[target.Path]
		return signature(owner, typeShape(owner.Declarations[target.Declaration].Extension))
	}
	signature = func(source semantic.Facts, hint *GoType) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if hint == nil {
			return nil
		}
		switch hint.Kind {
		case "function":
			if result.Result < len(hint.Results) && hint.Results[result.Result] != nil {
				out = append(out, structuralType(source.Path, hint.Results[result.Result]))
			}
			return nil
		case "function_ref":
			if hint.Bound {
				if hint.Target >= 0 {
					return declaration(semantic.SourceRef(source.Path, hint.Target))
				}
				return nil
			}
			at := semantic.SourceLocation{Path: source.Path, Span: hint.Site}
			if b, ok := methods.graph.Callables[at]; ok {
				for _, target := range b.Targets {
					if err := declaration(target.Ref); err != nil {
						return err
					}
				}
				return nil
			}
			if hint.Module == "" || len(methods.namespaces.importedFiles(source)[hint.Module]) != 0 {
				return nil
			}
			// A qualified identifier can also denote a method expression
			// on a type declared in another file of this package.
			fallthrough
		case "member":
			inputs := hint.Inputs
			if hint.Kind == "function_ref" {
				inputs = qualifierReceiver(hint.Module)
			}
			selection, err := methods.selectMember(ctx, source, hint.Site, hint.Name, inputs, limit)
			if err != nil {
				return err
			}
			for _, member := range selection.Members {
				if err := declaration(member.Ref); err != nil {
					return err
				}
			}
			return nil
		}
		for _, value := range methods.receiverValues(source.Path, hint) {
			typ := typeShape(value.Structural.Shape)
			origin := files[value.Structural.Path]
			if typ.Kind == "function" || typ.Kind == "function_ref" {
				if err := signature(origin, typ); err != nil {
					return err
				}
				continue
			}

			if typ.Bound {
				if typ.Target >= 0 {
					if err := declaration(semantic.SourceRef(origin.Path, typ.Target)); err != nil {
						return err
					}
				}
			} else if typ.Name != "" {
				for _, target := range goTypeTargets(origin, typ.Name, typ.Module, files, methods.namespaces) {
					if err := declaration(target.Ref); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	for _, hint := range result.Inputs {
		if err := signature(f, hint); err != nil {
			return nil, err
		}
	}
	return out, nil
}
