package frontend

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/frontend/ecmascript"
	"github.com/compforge/codegraph/internal/ir"
)

// ReferenceInput restricts a reverse lookup to the target language's
// source and configuration files. JS and TS share one module system.
func ReferenceInput(language, name string) bool {
	other := Detect(name)
	switch language {
	case "go":
		return other == "go" || other == "gomod"
	case "python":
		return other == "python" || other == "toml"
	default:
		js := ecmascript.Adapter{}
		return js.Compatible(language) && (js.Compatible(other) || other == "json")
	}
}

// ReferenceIndex holds candidate paths, without retaining source, syntax
// trees or compiler bindings. Import keys are files, or directories for Go.
type ReferenceIndex struct {
	documents []string // Both reverse edges and name occurrences use document ordinals.
	incoming  map[string][]int
	mentions  map[string][]mention
	manifests []string
	packages  bool
}

func NewReferenceIndex(language string) *ReferenceIndex {
	return &ReferenceIndex{incoming: map[string][]int{}, mentions: map[string][]mention{}, packages: language == "go"}
}

type mention struct {
	document int
	call     bool
}

// ReferenceCandidate contributes independent hints. A later proposal can
// shorten the path or add a call with the requested spelling.
type ReferenceCandidate struct {
	Path         string
	CallMatch    bool
	ReverseDepth int // One plus the import distance. Zero means no known path.
}

// ReferenceSearch tracks shortest paths for one declaration. Only the
// name and import index survives the request.
type ReferenceSearch struct {
	index   *ReferenceIndex
	name    string
	depth   map[string]int
	propose func(ReferenceCandidate)
}

// Search starts with the edges already known to the index. The same walk
// works for a completed session index and an initially empty cold scan.
func (x *ReferenceIndex) Search(ctx context.Context, document, name string, propose func(ReferenceCandidate)) (*ReferenceSearch, error) {
	s := &ReferenceSearch{index: x, name: name, depth: make(map[string]int), propose: propose}
	for _, p := range x.manifests {
		propose(ReferenceCandidate{Path: p})
	}
	for _, m := range x.mentions[name] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		propose(ReferenceCandidate{Path: x.documents[m.document], CallMatch: m.call})
	}
	return s, s.follow(ctx, s.key(document), 1)
}

func (s *ReferenceSearch) key(document string) string {
	if s.index.packages {
		return path.Dir(document)
	}
	return document
}

func (s *ReferenceSearch) shorten(key string, depth int) bool {
	if old := s.depth[key]; old != 0 && old <= depth {
		return false
	}
	s.depth[key] = depth
	return true
}

// +spec=Only a strictly shorter path reopens a module. New imports may
// shorten paths through previously indexed re-exports, including cycles.
// Membership in the same Go package costs no import hop.
// +link=component://docs/scheduler.md#反向查找调用者
func (s *ReferenceSearch) follow(ctx context.Context, key string, initial int) error {
	if !s.shorten(key, initial) {
		return ctx.Err()
	}
	work := []string{key}
	for i := 0; i < len(work); i++ {
		from := work[i]
		depth := s.depth[from]
		for _, document := range s.index.incoming[from] {
			if err := ctx.Err(); err != nil {
				return err
			}
			p := s.index.documents[document]
			to := s.key(p)
			next := depth
			if to != from {
				next++
				if !s.shorten(to, next) {
					continue
				}
				work = append(work, to)
			}
			s.propose(ReferenceCandidate{Path: p, ReverseDepth: next})
		}
	}
	return ctx.Err()
}

// Add uses the same scoped module lookup and caller overrides as
// forward discovery. All manifests have been configured before this pass.
func (s *ReferenceSearch) Add(ctx context.Context, d *Dependencies, f ir.Facts) error {
	x := s.index
	if IsManifest(f.Path) {
		x.manifests = append(x.manifests, f.Path)
		s.propose(ReferenceCandidate{Path: f.Path})
		return nil
	}
	document := len(x.documents)
	x.documents = append(x.documents, f.Path)
	// Record calls first so one entry per spelling and file preserves
	// the call hint even when the same token also appears as a reference.
	record := func(name string, call bool) {
		if name == "" {
			return
		}
		uses := x.mentions[name]
		if len(uses) > 0 && uses[len(uses)-1].document == document {
			return
		}
		// Detach names that an SDK may slice from the full source.
		x.mentions[strings.Clone(name)] = append(uses, mention{document: document, call: call})
		if name == s.name {
			s.propose(ReferenceCandidate{Path: f.Path, CallMatch: call})
		}
	}
	for _, c := range f.Calls {
		if err := ctx.Err(); err != nil {
			return err
		}
		record(c.Name, true)
	}
	for _, r := range f.References {
		if err := ctx.Err(); err != nil {
			return err
		}
		record(r.Name, false)
	}
	module := s.key(f.Path)
	depth := 0
	add := func(key string) {
		if d := s.depth[key]; d != 0 {
			if key != module {
				d++
			}
			if depth == 0 || d < depth {
				depth = d
			}
		}
		importers := x.incoming[key]
		if len(importers) == 0 || importers[len(importers)-1] != document {
			x.incoming[key] = append(importers, document)
		}
	}
	if x.packages {
		// Package imports must contribute every importer. The forward
		// resolver enumerates each package once, which loses fan-in here.
		add(module)
		for _, imp := range f.Imports {
			if err := ctx.Err(); err != nil {
				return err
			}
			if dir, ok := d.scope.Resolution.GoImportDir(imp.Path); ok {
				add(dir)
			}
		}
	} else if err := d.Visit(ctx, f, nil, func(dep Dependency) {
		if !IsManifest(dep.Path) {
			add(dep.Path)
		}
	}); err != nil {
		return err
	}
	if depth != 0 {
		s.propose(ReferenceCandidate{Path: f.Path, ReverseDepth: depth})
		return s.follow(ctx, module, depth)
	}
	return ctx.Err()
}
