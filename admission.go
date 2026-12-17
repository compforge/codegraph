package codegraph

import (
	"bytes"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/language"
	"github.com/compforge/codegraph/internal/language/adapters/project"
	"github.com/compforge/codegraph/internal/semantic"
)

// AdmissionPolicy separates material selection from graph publication. NodeKinds
// never restrict extraction or binding. Nil ParseTags and NodeKinds admit all;
// empty slices admit none. ExcludedTags apply to documents and ancestor directories.
// Recognized manifests still supply metadata when their tags are not selected for parsing.
// +spec=Resolve complete admitted source facts before selecting published nodes and endpoint-closed relations.
// +link=component://docs/admission.md
type AdmissionPolicy struct {
	ParseTags    []Tag
	ExcludedTags []Tag
	// NodeKinds selects the initial nodes; dependency bridges may add candidates.
	NodeKinds []NodeKind
	// GlobalVariablesOnly omits initial variable/constant selections in local or type
	// scopes, except function values identified by upstream signatures. It does
	// not change their kind or remove their binding facts.
	GlobalVariablesOnly bool
	// IncludeDependencyBridges retains captured storage, members directly read
	// or written by selected declarations, and paths between selected declarations.
	// Between published documents, direct uses also retain the local bindings
	// and members needed as endpoints after initializer attribution.
	// With GlobalVariablesOnly, dependencies of uncaptured local initializers
	// are attributed to their directly enclosing selected callable.
	IncludeDependencyBridges bool
}

// AnalysisAdmission returns a fresh policy for code understanding and impact
// consumers. Documents, directories and language namespaces remain as context.
// Git ignore evaluation belongs to the snapshot owner, not this library.
func AnalysisAdmission() *AdmissionPolicy {
	return &AdmissionPolicy{
		ParseTags:    []Tag{SourceTag},
		ExcludedTags: []Tag{DependencyTag, GeneratedTag, BuildOutputTag, CacheTag, MinifiedTag, ToolingTag, TestFixtureTag},
		NodeKinds: []NodeKind{DocumentNodeKind, DirectoryNodeKind, Module, Package, Namespace,
			Struct, Interface, Class, Type, TypeAlias, Enum, Record, Trait, Union,
			Function, Method, Constructor, Variable, Constant},
		GlobalVariablesOnly:      true,
		IncludeDependencyBridges: true,
	}
}

func cloneAdmission(p *AdmissionPolicy) *AdmissionPolicy {
	if p == nil {
		return nil
	}
	out := *p
	out.ParseTags = slices.Clone(p.ParseTags)
	out.ExcludedTags = slices.Clone(p.ExcludedTags)
	out.NodeKinds = slices.Clone(p.NodeKinds)
	return &out
}

func (b *Builder) excludedMaterial(d Document) string {
	p := b.opts.Admission
	if p == nil {
		return ""
	}
	if tag := b.tagMatcher.ExcludedBy(d, p.ExcludedTags); tag != "" {
		return fmt.Sprintf("%s excluded by %s material or ancestor tag", d.Path, tag)
	}
	return ""
}

func (b *Builder) parsesDocument(d Document) bool {
	if !b.allowed(d.Path) || b.excludedMaterial(d) != "" {
		return false
	}
	p := b.opts.Admission
	if p == nil || p.ParseTags == nil || project.Format(d.Path) != "" {
		return true
	}
	return slices.ContainsFunc(b.tagMatcher.DocumentTags(d), func(tag Tag) bool { return slices.Contains(p.ParseTags, tag) })
}

func documentFacts(d Document) semantic.Facts {
	f := language.DocumentOnly(d.Path, bytes.Clone(d.Content))
	f.Gitlink = d.Gitlink
	f.Symlink = d.Symlink
	return f
}

// admittedFiles also enforces material policy for externally extracted Facts.
// Raw extraction cache entries stay complete and independent of Builder policy.
func (b *Builder) admittedFiles(files map[string]semantic.Facts) (map[string]semantic.Facts, []Diagnostic) {
	if b.opts.Admission == nil {
		return files, nil
	}
	out := make(map[string]semantic.Facts, len(files))
	var excluded []Diagnostic
	for name, f := range files {
		d := Document{Path: name, Content: f.Source, Gitlink: f.Gitlink, Symlink: f.Symlink}
		if reason := b.excludedMaterial(d); reason != "" {
			excluded = append(excluded, Diagnostic{Code: "excluded_material", Subject: DocumentSubject,
				Message: reason, Location: location(f, semantic.Span{End: len(f.Source)})})
			continue
		}
		if !b.parsesDocument(d) {
			f = documentFacts(d)
		}
		out[name] = f
	}
	return out, excluded
}

func globalDeclaration(f semantic.Facts, i int, scopes map[int]int) bool {
	d := f.Declarations[i]
	// Lexical bindings handle anonymous function bodies and block-scoped variables,
	// neither of which necessarily has a declaration node as its parent.
	if scopeIndex, ok := scopes[i]; ok {
		scope := f.Lexical.Scopes[scopeIndex]
		if scope.Kind == "module" || scope.Kind == "namespace" {
			return true
		}
		// A namespace body has its own lexical block; nested blocks do not.
		return scope.Kind == "block" && scope.Parent >= 0 && f.Lexical.Scopes[scope.Parent].Kind == "namespace"
	}
	for parent := d.Parent; parent >= 0; parent = f.Declarations[parent].Parent {
		switch f.Declarations[parent].Kind {
		case "module", "namespace":
		default:
			return false
		}
	}
	return true
}
