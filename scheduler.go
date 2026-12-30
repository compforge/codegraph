package codegraph

import (
	"cmp"
	"context"
	"path"
	"slices"

	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
)

// scheduler owns the order of one request. The pending prefix consists
// of already staged paths and any remaining roots in caller order.
type scheduler struct {
	pending       []string
	roots, staged int
	allowed       func(string) bool
	dependencies  *frontend.Dependencies
	// A nil entry reserves a root or a path already selected for reading.
	candidates map[string]*documentCandidate
	owner      func(string) string
}

func (q *scheduler) follow(s *Session, files map[string]ir.Facts) {
	q.roots = len(q.pending)
	q.owner = func(name string) string { return s.config.resolution.Owner(name).Root }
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

// next reserves a wave. A failed batch must still report all its paths.
func (q *scheduler) next(limit int) []string {
	end := min(len(q.pending), limit)
	if q.staged > 0 && end > q.staged {
		// The previous wave exhausted all known work. These candidates
		// have not been through a compiler pass yet.
		q.rank(nil)
	}
	names := q.pending[q.staged:end]
	if q.dependencies != nil {
		for _, name := range names {
			q.candidates[name] = nil
		}
	}
	q.staged = end
	return names
}

func (q *scheduler) discover(ctx context.Context, files map[string]ir.Facts, added []string) error {
	if q.dependencies == nil {
		return nil
	}
	for _, name := range q.dependencies.Configure(files, added) {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, ok := files[name]
		if !ok {
			continue
		}
		if err := q.dependencies.Visit(ctx, f, func(dep frontend.Dependency) {
			q.propose(name, dep)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (q *scheduler) propose(from string, dep frontend.Dependency) {
	c := q.filter(dep.Path)
	if c == nil {
		return
	}
	if dep.Import != nil {
		c.imports[importSite{from, dep.Import.Start}] = true
	}
	if owner := q.owner(from); owner != "" && owner == q.owner(dep.Path) {
		c.local = true
	}
}

// +spec=Reject out-of-scope and selected paths before scoring. Repeated
// proposals add evidence to the same queued document.
// +link=component://docs/engine.md#根据导入事实调度
func (q *scheduler) filter(name string) *documentCandidate {
	if c, known := q.candidates[name]; known {
		return c
	}
	if !q.allowed(name) {
		return nil
	}
	c := &documentCandidate{manifest: frontend.IsManifest(name), imports: make(map[importSite]bool)}
	q.candidates[name] = c
	q.pending = append(q.pending, name)
	return c
}

func (q *scheduler) commit(diagnostics []Diagnostic) int {
	n := q.staged
	q.pending = q.pending[n:]
	q.roots = max(0, q.roots-n)
	q.staged = 0
	if q.dependencies != nil {
		q.rank(diagnostics)
	}
	return n
}

type importSite struct {
	path  string
	start int
}

type documentCandidate struct {
	imports         map[importSite]bool
	manifest, local bool
	score           int
}

// +spec=Only the unreserved dependency suffix may be reordered. A score
// changes latency, never membership or the completion condition.
// +link=component://docs/engine.md#根据导入事实调度
func (q *scheduler) rank(diagnostics []Diagnostic) {
	names := q.pending[max(q.roots, q.staged):]
	if len(names) < 2 {
		return
	}
	gaps := make(map[importSite]bool)
	for _, d := range diagnostics {
		if d.Code == "unresolved_import" {
			gaps[importSite{d.Location.Path, d.Location.StartByte}] = true
		}
	}
	for _, name := range names {
		c := q.candidates[name]
		c.score = c.priority(gaps)
	}
	slices.SortFunc(names, func(a, b string) int {
		x, y := q.candidates[a], q.candidates[b]
		if x.manifest != y.manifest {
			if x.manifest {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(y.score, x.score), cmp.Compare(a, b))
	})
}

func (c *documentCandidate) priority(gaps map[importSite]bool) int {
	// Each distinct site contributes once, with an extra vote for a
	// compiler-confirmed gap. Locality breaks ties between equal totals.
	votes := len(c.imports)
	for site := range c.imports {
		if gaps[site] {
			votes++
		}
	}
	score := 2 * votes
	if c.local {
		score++
	}
	return score
}
