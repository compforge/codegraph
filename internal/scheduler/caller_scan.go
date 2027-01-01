package scheduler

import (
	"context"
	"path"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/yackey-labs/gripgrep/match"
)

// CallerScan visits a fixed set of eligible sources. Import resolutions
// affect scan order only. A scan hint never admits a document for compilation.
// +link=component://docs/scheduler.md#反向查找调用者
type CallerScan struct {
	fallbackSize int // Number of paths after the component entry prefix.
	symbol       string
	matcher      match.Matcher
	paths        []string
	importers    map[string][]string
	priority     []string
	// An unscanned source is either in the priority queue (true) or
	// waiting in the original order (false). Completed paths are removed.
	pending map[string]bool
}

// NewCallerScan keeps the session's canonical paths independent of scan order.
// Only sites with both endpoints in scope can change the order.
func NewCallerScan(ctx context.Context, paths, entrypoints []string, root, symbol string, imports map[ir.ImportKey]ir.ImportResolution) (*CallerScan, error) {
	s := &CallerScan{paths: slices.Clone(paths), symbol: symbol, fallbackSize: len(paths)}
	if len(entrypoints) > 0 {
		s.fallbackSize -= OrderDocuments(s.paths, entrypoints)
	}
	dir := path.Dir(root)
	fallback := s.paths[len(paths)-s.fallbackSize:]
	slices.SortStableFunc(fallback, func(a, b string) int {
		return sharedDirectory(dir, b) - sharedDirectory(dir, a)
	})
	if len(imports) == 0 {
		return s, nil
	}
	s.pending = make(map[string]bool, len(paths))
	for _, name := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.pending[name] = false
	}
	s.importers = make(map[string][]string)
	var entries, matches []string
	for key, resolution := range imports {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, ok := s.pending[key.Document]; !ok {
			continue
		}
		match := slices.Contains(resolution.ImportedNames, symbol)
		for _, target := range resolution.Targets {
			if _, ok := s.pending[target]; !ok || key.Document == target {
				continue
			}
			nearby := path.Dir(target) == dir
			if nearby && match {
				matches = append(matches, key.Document)
			}
			// A nearby module entry may re-export the requested declaration.
			if target != root && s.importers[target] == nil && nearby {
				entries = append(entries, target)
			}
			s.importers[target] = append(s.importers[target], key.Document)
		}
	}
	s.prefer(matches)
	s.Follow(root)
	s.prefer(entries)
	return s, nil
}

// sharedDirectory returns the byte length of the common directory prefix.
func sharedDirectory(root, name string) int {
	n := 0
	for i := 0; i < min(len(root), len(name)) && root[i] == name[i]; i++ {
		if root[i] == '/' {
			n = i + 1
		}
	}
	return n
}

// Follow promotes importers once, even when later evidence shortens the
// reverse path or a cycle reaches the same module again.
func (s *CallerScan) Follow(module string) {
	if names := s.importers[module]; len(names) > 0 {
		s.prefer(names)
		delete(s.importers, module)
	}
}

func (s *CallerScan) prefer(names []string) {
	slices.Sort(names)
	for _, name := range names {
		if queued, ok := s.pending[name]; ok && !queued {
			s.pending[name] = true
			s.priority = append(s.priority, name)
		}
	}
}

// Next reserves one source until Commit, even if indexing it reveals a
// cycle back to that same path. Failed reads remain visible in Pending.
func (s *CallerScan) Next() string {
	if s.pending == nil {
		return s.paths[0]
	}
	for len(s.priority) == 0 {
		name := s.paths[0]
		s.paths = s.paths[1:]
		if _, ok := s.pending[name]; ok {
			s.pending[name] = true
			s.priority = append(s.priority, name)
		}
	}
	return s.priority[0]
}

func (s *CallerScan) Commit() {
	if s.pending == nil {
		s.paths = s.paths[1:]
		return
	}
	delete(s.pending, s.priority[0])
	if len(s.priority) == 1 {
		s.priority = s.priority[:0]
	} else {
		s.priority = s.priority[1:]
	}
}

func (s *CallerScan) HasPriority() bool { return len(s.priority) > 0 }

func (s *CallerScan) Pending() []string {
	if s.pending == nil {
		return slices.Clone(s.paths)
	}
	paths := slices.Clone(s.priority)
	for _, name := range s.paths {
		if queued, ok := s.pending[name]; ok && !queued {
			paths = append(paths, name)
		}
	}
	return paths
}

// CallerScanSize lets ordinary imports fill spare slots without closing
// the reverse scan. A missing module on a matching call path already
// supplies work for this goal.
// +link=component://docs/scheduler.md#反向查找调用者
func (s *Schedule) CallerScanSize(size, remaining int) int {
	slots := size - s.roots
	for _, name := range s.pending[s.roots:] {
		if slots <= 0 {
			break
		}
		c := s.candidates[name]
		if c.hasCallImport(s.callImports) {
			if remaining <= size {
				return 0
			}
			slots--
		} else if c.manifest || c.caller() {
			slots--
		}
	}
	return max(0, slots)
}

// CallerBatchSize preserves the affordable prefix. Once every read is
// spent, queued documents already charged to the scan can still advance
// the graph. Keep explicit roots and the relative order within both groups.
// +link=component://docs/scheduler.md#反向查找调用者
func (s *Schedule) CallerBatchSize(size, remaining int, scanned func(string) bool) int {
	if remaining >= size {
		return size
	}
	if remaining == 0 {
		slices.SortStableFunc(s.pending[s.roots:], func(a, b string) int {
			if scanned(a) == scanned(b) {
				return 0
			}
			if scanned(a) {
				return -1
			}
			return 1
		})
	}
	for i, name := range s.pending[:min(size, s.Len())] {
		if !scanned(name) {
			if remaining == 0 {
				// Let the normal read report the first blocked path.
				return max(1, i)
			}
			remaining--
		}
	}
	return min(size, s.Len()+remaining)
}
