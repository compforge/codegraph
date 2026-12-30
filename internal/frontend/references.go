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

// IndexReferences uses the same scoped module lookup and caller overrides as
// forward discovery. All manifests have been configured before this pass.
func (d *Dependencies) IndexReferences(ctx context.Context, x *ReferenceIndex, f ir.Facts) error {
	if IsManifest(f.Path) {
		x.manifests = append(x.manifests, f.Path)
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
	add := func(key string) {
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
			if dir, ok := d.resolution.GoImportDir(imp.Path); ok {
				add(dir)
			}
		}
		return ctx.Err()
	}
	return d.Visit(ctx, f, nil, func(dep Dependency) {
		if !IsManifest(dep.Path) {
			add(dep.Path)
		}
	})
}

// Candidates follows reverse imports through aliases and forwarding modules.
// Mentions also cover methods invoked through independently typed receivers.
// +spec=Only the compiler can confirm that a candidate calls the target.
// +link=component://docs/engine.md#反向查找调用者
func (x *ReferenceIndex) Candidates(ctx context.Context, document, name string, propose func(path string, dependent bool)) error {
	for _, p := range x.manifests {
		propose(p, false)
	}
	for _, p := range x.mentions[name] {
		if err := ctx.Err(); err != nil {
			return err
		}
		propose(p, false)
	}
	var work []string
	seen := make(map[string]bool)
	enqueue := func(key string) {
		if x.packages {
			key = path.Dir(key)
		}
		if !seen[key] {
			seen[key] = true
			work = append(work, key)
		}
	}
	enqueue(document)
	for i := 0; i < len(work); i++ {
		for _, p := range x.incoming[work[i]] {
			if err := ctx.Err(); err != nil {
				return err
			}
			propose(p, true)
			enqueue(p)
		}
	}
	return ctx.Err()
}
