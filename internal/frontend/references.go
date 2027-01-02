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
	incoming  map[string][]importer
	mentions  map[string][]mention
	required  []string
	packages  bool
}

func NewReferenceIndex(language string) *ReferenceIndex {
	return &ReferenceIndex{incoming: map[string][]importer{}, mentions: map[string][]mention{}, packages: language == "go"}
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
	ValueUse     bool // The matched import may pass the function as a value.
	ReverseDepth int  // One plus the import distance. Zero means no known path.
}

// ReferenceSearch tracks shortest paths for one declaration. Only the
// name and import index survives the request.
type ReferenceSearch struct {
	index   *ReferenceIndex
	name    string
	depth   map[string]map[string]int
	propose func(ReferenceCandidate)
}

// Search starts with the edges already known to the index. The same walk
// works for a completed session index and an initially empty cold scan.
func (x *ReferenceIndex) Search(ctx context.Context, document string, demand ir.CallerDemand, propose func(ReferenceCandidate)) (*ReferenceSearch, error) {
	s := &ReferenceSearch{index: x, name: demand.Name, depth: make(map[string]map[string]int), propose: propose}
	for _, p := range x.required {
		propose(ReferenceCandidate{Path: p})
	}
	for _, m := range x.mentions[demand.Name] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		propose(ReferenceCandidate{Path: x.documents[m.document], CallMatch: m.call})
	}
	var roots []route
	if len(demand.Exports) == 0 {
		roots = append(roots, route{module: s.key(document), depth: 1})
	}
	for _, name := range demand.Exports {
		roots = append(roots, route{module: document, name: name, depth: 1})
	}
	return s, s.follow(ctx, roots)
}

func (s *ReferenceSearch) key(document string) string {
	if s.index.packages {
		return path.Dir(document)
	}
	return document
}

type importUse uint8

const (
	_ importUse = iota // Unknown spelling, including package imports.
	localUse
	forwardedName
	forwardedWildcard
	valueUse
)

// Keep syntactic forms distinct from quoted names such as "*" and "".
// An empty imported spelling cannot narrow the walk.
type importer struct {
	document           int
	imported, exported string
	use                importUse
}

type route struct {
	module, name string
	depth        int
}

func (s *ReferenceSearch) cross(from route, edge importer, work []route) []route {
	if from.name != "" && edge.imported != "" && from.name != edge.imported {
		return work
	}
	p := s.index.documents[edge.document]
	to := s.key(p)
	depth := from.depth
	if to != from.module {
		depth++
	}
	// Each Go source records its own package membership. Crossing
	// packages schedules the directory, membership proposes its files.
	if (s.index.packages && to == from.module) || (from.name != "" && edge.use == localUse) {
		s.propose(ReferenceCandidate{Path: p, ReverseDepth: depth})
		return work
	}
	name := ""
	switch edge.use {
	case valueUse, localUse:
		// +why=A direct call consumes a known export above. Once the name
		// is lost, the call may return the target, as in invoke(get()).
		// +link=component://docs/scheduler.md#按导出名追踪
		// Report the use independently of distance. A shorter route
		// to this module may have been recorded before the value use.
		s.propose(ReferenceCandidate{Path: p, ValueUse: true})
	case forwardedWildcard:
		name = from.name
	case forwardedName:
		if from.name != "" {
			name = edge.exported
		}
	}
	return append(work, route{module: to, name: name, depth: depth})
}

// +spec=Only a shorter path reopens the same module and export. A second
// alias can independently reach new callers even at a greater distance.
// +link=component://docs/scheduler.md#反向查找调用者
func (s *ReferenceSearch) follow(ctx context.Context, work []route) error {
	for i := 0; i < len(work); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		from := work[i]
		depths := s.depth[from.module]
		if old := depths[from.name]; old != 0 && old <= from.depth {
			continue
		}
		if depths == nil {
			depths = make(map[string]int)
			s.depth[from.module] = depths
		}
		depths[from.name] = from.depth
		if !s.index.packages && from.depth > 1 {
			s.propose(ReferenceCandidate{Path: from.module, ReverseDepth: from.depth})
		}
		for _, edge := range s.index.incoming[from.module] {
			if err := ctx.Err(); err != nil {
				return err
			}
			work = s.cross(from, edge, work)
		}
	}
	return ctx.Err()
}

// Require includes a path independently of the queried name, including on
// subsequent searches. Manifests provide context and failed parses need a
// document diagnostic even when no reference could be extracted.
func (s *ReferenceSearch) Require(path string) {
	s.index.required = append(s.index.required, path)
	s.propose(ReferenceCandidate{Path: path})
}

// Add uses the same scoped module lookup and caller overrides as
// forward discovery. All manifests have been configured before this pass.
func (s *ReferenceSearch) Add(ctx context.Context, d *Dependencies, f ir.Facts) error {
	x := s.index
	if IsManifest(f.Path) {
		s.Require(f.Path)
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
	var work []route
	add := func(key string, edge importer) {
		edge.document = document
		importers := x.incoming[key]
		if len(importers) > 0 && importers[len(importers)-1] == edge {
			return
		}
		x.incoming[key] = append(importers, edge)
		for name, depth := range s.depth[key] {
			work = s.cross(route{module: key, name: name, depth: depth}, edge, work)
		}
	}
	if x.packages {
		// Package imports must contribute every importer. The forward
		// resolver enumerates each package once, which loses fan-in here.
		add(module, importer{})
		for _, imp := range f.Imports {
			if err := ctx.Err(); err != nil {
				return err
			}
			if dir, ok := d.scope.Resolution.GoImportDir(imp.Path); ok {
				add(dir, importer{})
			}
		}
	} else if err := indexImports(ctx, d, f, add); err != nil {
		return err
	}
	return s.follow(ctx, work)
}

// Store source facts, never the outcome of a particular subject's search.
// A later query can follow another export through the same index.
func indexImports(ctx context.Context, d *Dependencies, f ir.Facts, add func(string, importer)) error {
	var values map[string]bool
	if len(f.Imports) > 0 && (ecmascript.Adapter{}).Compatible(f.Language) && f.HasStaticBindings() {
		values = f.NonCallUses()
	}
	return d.Visit(ctx, f, f.DemandImports(ir.AllExports), func(dep Dependency) {
		if IsManifest(dep.Path) {
			return
		}
		if dep.Import.Path == "" || len(f.Imports[dep.Import.Ordinal].Bindings) == 0 {
			add(dep.Path, importer{})
			return
		}
		if values == nil {
			add(dep.Path, importer{use: valueUse})
			return
		}
		for _, b := range f.Imports[dep.Import.Ordinal].Bindings {
			if b.ReExport && b.Form == ir.FormWildcard {
				add(dep.Path, importer{use: forwardedWildcard})
				continue
			}
			if b.Form != ir.FormNamed || b.Name == "" || b.Local == "" {
				add(dep.Path, importer{use: valueUse})
				continue
			}
			edge := importer{imported: strings.Clone(b.Name)}
			switch {
			case b.ReExport:
				edge.use = forwardedName
				edge.exported = strings.Clone(b.Local)
			case values[b.Local]:
				edge.use = valueUse
			default:
				// A direct call consumes the binding. A local export
				// independently forwards it under each public name.
				edge.use = localUse
				for _, item := range f.ExportItems {
					if item.Local == b.Local {
						add(dep.Path, importer{imported: edge.imported, exported: strings.Clone(item.Name), use: forwardedName})
					}
				}
			}
			add(dep.Path, edge)
		}
	})
}
