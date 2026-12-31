package ir

import (
	"context"
	"iter"
	"slices"
	"sort"
)

// View extends the backend index with semantic queries and serialization.
// +spec=Each backend can project the same facts repeatedly. Consumers
// receive detached pointers and slices.
// +link=component://docs/ir/README.md#共享索引
type View struct {
	imports map[string][]ModuleResolution
	EmitIndex
	groups            map[Ref]*Symbol
	declarationGroups map[string][][]int
	bindings          []ReferenceBinding
	uses              map[string][]Use
	recordedFindings  []Finding
}

func (g *Result) View(ctx context.Context) (View, error) {
	index, err := g.EmitIndex(ctx)
	if err != nil {
		return View{}, err
	}
	v := View{imports: g.Index.imports, EmitIndex: index, groups: g.Index.groups, bindings: g.Bindings, uses: g.Uses, recordedFindings: g.recordedFindings}
	if len(v.groups) == 0 {
		return v, nil
	}
	v.declarationGroups = make(map[string][][]int)
	for path, f := range g.Index.Files {
		if err := ctx.Err(); err != nil {
			return View{}, err
		}
		if len(f.DeclarationGroups) > 0 {
			v.declarationGroups[path] = f.DeclarationGroups
		}
	}
	return v, nil
}

func detached[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func (v View) Findings() iter.Seq[Finding] { return findings(v.recordedFindings, v.imports) }

func (u Use) detached() Use {
	u.Direct = detached(u.Direct)
	u.Qualifier = detached(u.Qualifier)
	u.Bindings = slices.Clone(u.Bindings)
	for i, b := range u.Bindings {
		u.Bindings[i].Location = detached(b.Location)
	}
	return u
}

// Uses includes unresolved sites and roles omitted from navigation at O1.
func (v View) Uses(path string) iter.Seq[Use] {
	return func(yield func(Use) bool) {
		for _, u := range v.uses[path] {
			if !yield(u.detached()) {
				return
			}
		}
	}
}

// UseSpans yields document-local IDs in analysis order without copying bindings.
func (v View) UseSpans(path string) iter.Seq2[int, Span] {
	return func(yield func(int, Span) bool) {
		for id, u := range v.uses[path] {
			_, _, span := v.Syntax(path, u.UseSite)
			if !yield(id, span) {
				return
			}
		}
	}
}

// Use returns a detached use and its optional finding for an ID from UseSpans.
func (v View) Use(path string, id int) (Use, *Finding) {
	u := v.uses[path][id]
	var finding *Finding
	if u.FindingID != 0 {
		finding = detached(&v.recordedFindings[u.FindingID-1])
	}
	return u.detached(), finding
}

func (v View) Syntax(path string, site UseSite) (string, string, Span) {
	return v.files[path].syntax(site)
}

func (v View) Bindings() iter.Seq[ReferenceBinding] {
	return func(yield func(ReferenceBinding) bool) {
		for _, b := range v.bindings {
			b.Targets = slices.Clone(b.Targets)
			if !yield(b) {
				return
			}
		}
	}
}

func (v View) SymbolOf(ref Ref) Symbol {
	s := symbolOf(v.groups, ref)
	s.Declarations = slices.Clone(s.Declarations)
	return s
}

// SourceFile offers source coordinates and text without lending out buffers.
type SourceFile struct {
	Path, Language, Gitlink, Symlink string
	source                           []byte
	lines                            []int
	manifest                         *Manifest
}

func (f Facts) SourceFile() SourceFile {
	return SourceFile{Path: f.Path, Language: f.Language, Gitlink: f.Gitlink, Symlink: f.Symlink, source: f.Source, lines: f.LineStarts, manifest: f.Manifest}
}
func (f SourceFile) Manifest() *Manifest   { return detached(f.manifest) }
func (f SourceFile) Text(span Span) string { return string(f.source[span.Start:span.End]) }
func (f SourceFile) Position(offset int) (line, column int) {
	line = max(1, sort.Search(len(f.lines), func(i int) bool { return f.lines[i] > offset }))
	return line, offset - f.lines[line-1] + 1
}
