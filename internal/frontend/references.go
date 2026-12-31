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
	incoming  map[string][]string
	mentions  map[string][]string
	manifests []string
	packages  bool
}

func NewReferenceIndex(language string) *ReferenceIndex {
	return &ReferenceIndex{incoming: map[string][]string{}, mentions: map[string][]string{}, packages: language == "go"}
}

// ReferenceSearch tracks the reverse closure for a single declaration.
// Only the index survives the request. New edges can reach importers that
// were scanned earlier, including aliases and forwarding modules.
type ReferenceSearch struct {
	index   *ReferenceIndex
	name    string
	reached map[string]bool
	propose func(path string, dependent bool)
}

// Search starts with the edges already known to the index. The same walk
// works for a completed session index and an initially empty cold scan.
func (x *ReferenceIndex) Search(ctx context.Context, document, name string, propose func(path string, dependent bool)) (*ReferenceSearch, error) {
	s := &ReferenceSearch{index: x, name: name, reached: make(map[string]bool), propose: propose}
	for _, p := range x.manifests {
		propose(p, false)
	}
	for _, p := range x.mentions[name] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		propose(p, false)
	}
	return s, s.follow(ctx, document)
}

func (s *ReferenceSearch) key(document string) string {
	if s.index.packages {
		return path.Dir(document)
	}
	return document
}

// +spec=Follow each reachable module once. Only the compiler can confirm
// whether a proposed file contains a call to the declaration.
// +link=component://docs/scheduler.md#反向查找调用者
func (s *ReferenceSearch) follow(ctx context.Context, document string) error {
	key := s.key(document)
	if s.reached[key] {
		return ctx.Err()
	}
	s.reached[key] = true
	work := []string{key}
	for i := 0; i < len(work); i++ {
		for _, p := range s.index.incoming[work[i]] {
			if err := ctx.Err(); err != nil {
				return err
			}
			s.propose(p, true)
			k := s.key(p)
			if !s.reached[k] {
				s.reached[k] = true
				work = append(work, k)
			}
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
		s.propose(f.Path, false)
		return nil
	}
	// A single spelling may occur many times in a file. Detach the retained
	// key because an SDK can supply a substring of the complete input.
	mention := func(name string) {
		if name == "" {
			return
		}
		paths := x.mentions[name]
		if len(paths) > 0 && paths[len(paths)-1] == f.Path {
			return
		}
		x.mentions[strings.Clone(name)] = append(paths, f.Path)
		if name == s.name {
			s.propose(f.Path, false)
		}
	}
	for _, r := range f.References {
		if err := ctx.Err(); err != nil {
			return err
		}
		mention(r.Name)
	}
	for _, c := range f.Calls {
		if err := ctx.Err(); err != nil {
			return err
		}
		mention(c.Name)
	}
	dependent := false
	add := func(key string) {
		dependent = dependent || s.reached[key]
		paths := x.incoming[key]
		if len(paths) == 0 || paths[len(paths)-1] != f.Path {
			x.incoming[key] = append(paths, f.Path)
		}
	}
	if x.packages {
		// Package imports must contribute every importer. The forward
		// resolver enumerates each package once, which loses fan-in here.
		add(path.Dir(f.Path))
		for _, imp := range f.Imports {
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
	if dependent {
		s.propose(f.Path, true)
		return s.follow(ctx, f.Path)
	}
	return ctx.Err()
}
