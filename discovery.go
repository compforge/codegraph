package codegraph

import (
	"context"
	"path"

	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/scheduler"
)

// Discovery can consult the scoped catalog before a file is admitted.
// Only the evaluator reads source and submits it for extraction.
func (s *Session) dependencies(files map[string]ir.Facts, allowed func(string) bool) *frontend.Dependencies {
	var directories map[string][]string
	directory := func(dir string) []string {
		if directories == nil {
			directories = make(map[string][]string)
			for name := range s.catalog {
				if allowed(name) {
					parent := path.Dir(name)
					directories[parent] = append(directories[parent], name)
				}
			}
		}
		return directories[dir]
	}
	loaded := ir.AdmittedModules(files)
	lookup := func(name string) ir.ModuleFile {
		if f := loaded(name); f.Present {
			return f
		}
		if !allowed(name) {
			return ir.ModuleFile{}
		}
		return ir.ModuleFile{Present: true, Language: frontend.Detect(name)}
	}
	return frontend.NewDependencies(lookup, directory, s.config.resolution.WithGoModule(s.config.opts.ModulePath))
}

func (e *evaluator) discover(ctx context.Context, added []string) error {
	if e.dependencies == nil {
		return nil
	}
	files := e.batch.documents
	paths := e.dependencies.Configure(files, added)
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
		if name == e.schedule.Goal().Path() {
			demand = e.demand
		}
		if err := e.dependencies.Visit(ctx, f, demand, func(dep frontend.Dependency) {
			p := scheduler.Proposal{
				Path: dep.Path, Manifest: frontend.IsManifest(dep.Path),
				Local: owner != "" && owner == e.batch.resolution.Owner(dep.Path).Root,
			}
			if dep.Import != nil {
				p.Import = scheduler.Site{Path: name, Start: dep.Import.Start}
				// A back edge can consume a different export of the root.
				// Revisit its facts once with all imports enabled.
				if e.demand != nil && dep.Path == e.schedule.Goal().Path() {
					e.demand = nil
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
