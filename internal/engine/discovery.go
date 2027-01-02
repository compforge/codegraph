package engine

import (
	"context"
	"path"

	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/scheduler"
)

// Discovery can consult the scoped catalog before a file is admitted.
// Only the evaluator reads source and submits it for extraction.
func (v *searchScope) dependencies(scope *ir.AnalysisScope) *frontend.Dependencies {
	var directories map[string][]string
	directory := func(dir string) []string {
		if directories == nil {
			directories = make(map[string][]string)
			for name := range v.candidates {
				if v.allows(name) {
					parent := path.Dir(name)
					directories[parent] = append(directories[parent], name)
				}
			}
		}
		return directories[dir]
	}
	loaded := ir.AdmittedModules(scope.Files)
	lookup := func(name string) ir.ModuleFile {
		if f := loaded(name); f.Present {
			return f
		}
		if !v.allows(name) {
			return ir.ModuleFile{}
		}
		return ir.ModuleFile{Present: true, Language: frontend.Detect(name)}
	}
	return frontend.NewDependencies(scope, lookup, directory)
}

func (e *evaluator) discover(ctx context.Context, added []string) error {
	if e.dependencies == nil {
		return nil
	}
	paths := e.dependencies.Revisit(added)
	if e.calleeDemand != nil {
		var err error
		paths, err = e.calleeDemand.Revisit(ctx, e.batch.sources, e.subject, paths)
		if err != nil {
			return err
		}
	}
	return e.discoverImports(ctx, paths)
}

func (e *evaluator) discoverImports(ctx context.Context, paths []string) error {
	g := e.batch.sources
	files := g.Files
	for len(paths) > 0 {
		name := paths[0]
		paths = paths[1:]
		if err := ctx.Err(); err != nil {
			return err
		}
		f, ok := files[name]
		if !ok {
			continue
		}
		owner := e.batch.resolution.Owner(name).Root
		var demand ir.ImportDemand
		var err error
		if e.schedule.NeedsIndex() {
			demand, err = pipeline.CallerImports(ctx, g, name, e.callerDemand)
		} else if e.calleeDemand != nil {
			demand, err = e.calleeDemand.Imports(ctx, g, e.subject, name)
		} else {
			demand = f.DemandImports(ir.DependencyClosure)
		}
		if err != nil {
			return err
		}
		if err := e.dependencies.Visit(ctx, f, demand, func(dep frontend.Dependency) {
			p := scheduler.Proposal{
				Path: dep.Path, Import: dep.Import, Manifest: frontend.IsManifest(dep.Path),
				Local: owner != "" && owner == e.batch.resolution.Owner(dep.Path).Root,
			}
			if e.subject.IsDeclaration() && dep.Import.Path != "" && pipeline.FollowImport(g, e.calleeDemand, dep.Import, dep.Path, demand) {
				if _, admitted := files[dep.Path]; admitted {
					paths = append(paths, dep.Path)
				}
			}
			e.schedule.Propose(p)
		}); err != nil {
			return err
		}
	}
	return nil
}
