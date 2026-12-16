package golang

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

func resolveReferences(ctx context.Context, result *semantic.Graph, files map[string]semantic.Facts, names []string, methods *methodIndex, limit int) error {
	bind := func(path string, ordinal int, targets []Ref, c semantic.Confidence, basis string, kind pkg.RelationKind) error {
		if len(targets) > result.Remaining(limit) {
			return ErrEdgeLimit
		}
		b := semantic.ReferenceBinding{Basis: basis, Operation: kind}
		for _, target := range targets {
			b.Targets = append(b.Targets, bindingTarget{Ref: target, Confidence: c})
		}
		// +spec=A Go callee bound to a single type declaration is a conversion, including imported names and aliases.
		// +link=component://docs/languages.md#go
		if kind == semantic.CallTargetUse && len(targets) == 1 && methods.namespaces.Entities[targets[0]].IsType() {
			b.Operation = semantic.TypeConversion
		}
		return result.Bind(files[path], ordinal, b, limit)
	}
	for _, name := range names {
		f := files[name]
		imports := methods.namespaces.importedFiles(f)
		for ordinal, r := range f.CandidateReferences {
			if err := ctx.Err(); err != nil {
				return err
			}
			targets := []Ref{}
			confidence, basis := semantic.Constrained, "lexical_name"
			if usage(r.Extension).Key != nil {
				var ordinary bool
				var err error
				targets, ordinary, err = goCompositeKeyTargets(ctx, f, r, files, methods.namespaces, result.Remaining(limit))
				if err != nil {
					return err
				}
				if !ordinary {
					if err := bind(name, ordinal, targets, semantic.Constrained, "composite_field", "writes"); err != nil {
						return err
					}
					continue
				}
			}
			receivers := usage(r.Extension).Receivers
			if !r.Member && r.Receiver != "" && len(imports[r.Receiver]) == 0 {
				receivers = []*GoType{{Name: r.Receiver}}
			}
			if r.Member || len(receivers) > 0 {
				found, _, err := goMembers(ctx, f, r.Name, receivers, files, methods, result.Remaining(limit))
				if err != nil {
					return err
				}
				for _, member := range found {
					targets = append(targets, member.Ref)
				}
				if err := bind(name, ordinal, targets, semantic.Constrained, "receiver_type", r.UseKind()); err != nil {
					return err
				}
				continue
			}
			target, state := f.Local(r)
			if state != semantic.NotApplicable {
				if state == semantic.Bound {
					targets = append(targets, semantic.SourceRef(name, target))
					confidence, basis = "exact", "lexical_binding"
				}
			} else if r.Receiver != "" && f.Language == "go" {
				for _, targetPath := range imports[r.Receiver] {
					for i, d := range files[targetPath].Declarations {
						if d.Parent == -1 && d.Receiver == "" && d.Name == r.Name && exported(d.Name) {
							targets = append(targets, semantic.SourceRef(targetPath, i))
						}
					}
				}
				basis = "imported_name"
			} else if r.Receiver == "" {
				for _, targetPath := range methods.namespaces.ScopeFiles(f) {
					target := files[targetPath]
					// Go package scope can cross files. Other languages stay file-local until
					// explicit module bindings are resolved; never pair across languages.
					if targetPath != name && (f.Language != "go" || target.Language != "go" || path.Dir(targetPath) != path.Dir(name) || target.Package != f.Package || strings.HasSuffix(targetPath, "_test.go") && !strings.HasSuffix(name, "_test.go")) {
						continue
					}
					for i, d := range target.Declarations {
						if d.Parent == -1 && d.Receiver == "" && d.Name == r.Name {
							targets = append(targets, semantic.SourceRef(targetPath, i))
						}
					}
				}
			}
			// Imported module identifiers are not declaration references themselves.
			moduleName := r.Receiver == "" && len(imports[r.Name]) > 0
			if f.Language == "go" && r.Receiver == "" {
				for _, imp := range f.Imports {
					alias := imp.Alias
					if alias == "" {
						alias = path.Base(imp.Path)
					}
					if alias == r.Name {
						moduleName = true
					}
				}
			}
			if len(targets) > 0 || (state == semantic.NotApplicable && !moduleName) {
				if err := bind(name, ordinal, targets, confidence, basis, r.UseKind()); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func references(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	return resolveReferences(ctx, g, g.Scope.Files, paths, methodsFor(g), limit)
}
