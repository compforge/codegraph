package codegraph

import (
	"context"
	"path"
	"slices"

	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
)

// scheduler keeps explicit roots first and appends each in-scope dependency
// once. Paths stay pending until their whole batch has been published.
type scheduler struct {
	pending      []string
	seen         map[string]bool
	allowed      func(string) bool
	dependencies *frontend.Dependencies
}

func (q *scheduler) follow(s *Session, files map[string]ir.Facts) {
	allowed := q.allowed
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
	q.dependencies = frontend.NewDependencies(lookup, directory, s.config.resolution.WithGoModule(s.config.opts.ModulePath))
}

func (q *scheduler) discover(ctx context.Context, files map[string]ir.Facts, added []string) error {
	if q.dependencies == nil {
		return nil
	}
	paths := added
	if q.dependencies.Configure(files, added) {
		paths = sortedFiles(files)
	}
	start := len(q.pending)
	add := func(name string) {
		if !q.seen[name] && q.allowed(name) {
			q.seen[name] = true
			q.pending = append(q.pending, name)
		}
	}
	for _, name := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f, ok := files[name]; ok {
			if err := q.dependencies.Visit(ctx, f, add); err != nil {
				return err
			}
		}
	}
	slices.Sort(q.pending[start:])
	return nil
}
