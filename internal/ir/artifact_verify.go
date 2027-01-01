package ir

import (
	"context"
	"fmt"
	"path"

	"github.com/compforge/codegraph/pkg"
)

// Loaded records have not passed through the producers that normally guarantee
// valid source ranges and table indexes. Check them before exposing the View.
func (g *Result) verifyArtifact(ctx context.Context) error {
	directories := make(map[Ref]bool)
	for path, f := range g.Files {
		for dir := range Ancestors(path) {
			if directories[dir] {
				break
			}
			if g.Nodes[dir].NodeKind != pkg.DirectoryNodeKind {
				return fmt.Errorf("%s: missing directory %q", path, dir.Path)
			}
			directories[dir] = true
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if e, ok := g.Nodes[DocumentRef(path)]; !ok || e.NodeKind != pkg.DocumentNodeKind {
			return fmt.Errorf("%s: missing document", path)
		}
		for i := range f.Declarations {
			if _, ok := g.Nodes[DeclarationRef(path, i)]; !ok {
				return fmt.Errorf("%s: missing declaration %d", path, i)
			}
		}
		if m := f.Manifest; m != nil && (!inSource(m.NameSpan, f.Source) || !inSource(m.VersionSpan, f.Source)) {
			return fmt.Errorf("%s: invalid manifest location", path)
		}
		for i, r := range f.ResourceReferences {
			if !inSource(r.Span, f.Source) {
				return fmt.Errorf("%s: invalid resource location %d", path, i)
			}
		}
		for _, u := range g.Uses[path] {
			if u.Level != "" && u.Level.Validate() != nil {
				return fmt.Errorf("%s: invalid level %q for use %d", path, u.Level, u.Ordinal)
			}
			if u.CrossDocument != u.crossesDocument(path) {
				return fmt.Errorf("%s: inconsistent document boundary for use %d", path, u.Ordinal)
			}
			if u.FindingID < 0 || u.FindingID > len(g.recordedFindings) {
				return fmt.Errorf("%s: invalid finding ID %d", path, u.FindingID)
			}
			if u.FindingID != 0 {
				finding := g.recordedFindings[u.FindingID-1]
				_, _, span := u.Syntax(f)
				if finding.Path != path || finding.Span != span || finding.Owner != SourceRef(path, u.Owner) {
					return fmt.Errorf("%s: finding %d does not belong to use %d", path, u.FindingID, u.Ordinal)
				}
			}
			if u.Form == pkg.Decorates && (u.Decorated < -1 || u.Decorated >= len(f.Declarations)) {
				return fmt.Errorf("%s: invalid decorated declaration %d", path, u.Decorated)
			}
			for _, b := range u.Bindings {
				const roles = RoleRead | RoleWrite | RoleType | RoleCall | RoleCapture | RoleResource | RoleDecorator
				if b.Roles&^roles != 0 ||
					(u.Form == pkg.UsesResource && b.Roles != RoleResource) ||
					(u.Form != pkg.UsesResource && b.Roles&RoleResource != 0) ||
					(b.Roles&RoleDecorator != 0 && u.Form != pkg.Decorates) {
					return fmt.Errorf("%s: invalid roles for use %d", path, u.Ordinal)
				}
				if !g.validLocation(b.Location) || !b.Confidence.Valid() {
					return fmt.Errorf("%s: invalid proof for use %d", path, u.Ordinal)
				}
			}
		}
		for _, o := range g.Occurrences[path] {
			if err := g.verifyOccurrence(&f, o); err != nil {
				return fmt.Errorf("%s: %s occurrence %d: %w", path, o.Kind, o.Ordinal, err)
			}
		}
	}
	for _, e := range g.Nodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.Ref.IsDirectory() || e.NodeKind == pkg.DirectoryNodeKind {
			if !directories[e.Ref] || e.NodeKind != pkg.DirectoryNodeKind || e.Location != nil || e.Name != path.Base(e.Ref.Path) {
				return fmt.Errorf("invalid directory %+v", e.Ref)
			}
		} else if !g.validRef(e.Ref) || !e.NodeKind.IsPublic() || !g.validLocation(e.Location) || !g.validLocation(e.NameLocation) || !g.validLocation(e.SignatureLocation) {
			return fmt.Errorf("invalid entity %+v", e.Ref)
		}
		if s := e.Summary; s != nil {
			if !e.Ref.IsDeclaration() || !e.Callable {
				return fmt.Errorf("function summary without callable declaration: %+v", e.Ref)
			}
			for _, at := range s.Returns {
				if at.Start >= at.End || !inSource(at, g.Files[e.Ref.Path].Source) {
					return fmt.Errorf("invalid return %v for %+v", at, e.Ref)
				}
			}
		}
		for _, c := range e.Comments {
			if e.Location == nil || !inSource(c.Span, g.Files[e.Location.Path].Source) {
				return fmt.Errorf("invalid comment for %+v", e.Ref)
			}
		}
		for _, d := range e.Documentation {
			if e.Location == nil || !inSource(d.Span, g.Files[e.Location.Path].Source) {
				return fmt.Errorf("invalid documentation for %+v", e.Ref)
			}
		}
	}
	for i, e := range g.Edges {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.Level != "" && e.Level.Validate() != nil {
			return fmt.Errorf("invalid edge level %q at %d", e.Level, i)
		}
		if !g.validLocation(&SourceLocation{e.Path, e.Span}) || !e.RelationKind.IsPublic() && e.RelationKind != DecoratorBinding {
			return fmt.Errorf("invalid edge %d at %s", i, e.Path)
		}
		var strongest Confidence
		seen := make(map[EvidenceKey]bool)
		for _, proof := range e.Evidence {
			if len(e.Evidence) > 1 {
				key := proof.Key()
				if seen[key] {
					return fmt.Errorf("duplicate evidence for edge %d", i)
				}
				seen[key] = true
			}
			if !g.validLocation(proof.Location) || !proof.Confidence.Valid() {
				return fmt.Errorf("invalid evidence for edge %d", i)
			}
			strongest = strongest.Stronger(proof.Confidence)
		}
		if !e.Confidence.Valid() || strongest != e.Confidence {
			return fmt.Errorf("inconsistent confidence for edge %d", i)
		}
	}
	for i, finding := range g.recordedFindings {
		if _, ok := g.Nodes[finding.Owner]; finding.Owner != (Ref{}) && !ok {
			return fmt.Errorf("invalid owner for finding %d at %s", i+1, finding.Path)
		}
		if !g.validLocation(&SourceLocation{finding.Path, finding.Span}) {
			return fmt.Errorf("invalid finding %d at %s", i+1, finding.Path)
		}
	}
	return g.verifyReferences(ctx)
}

func (g *Result) verifyReferences(ctx context.Context) error {
	for _, b := range g.Bindings {
		if err := ctx.Err(); err != nil {
			return err
		}
		if b.Origin != "" && (!b.Origin.OutsideRepository() || len(b.Targets) != 0) {
			return fmt.Errorf("%s: inconsistent reference origin %q", b.Path, b.Origin)
		}
		if b.Reference < 0 || b.Reference >= len(g.Files[b.Path].References) {
			return fmt.Errorf("%s: invalid binding ordinal %d", b.Path, b.Reference)
		}
		for _, t := range b.Targets {
			if _, ok := g.Nodes[t.Ref]; !ok || !t.Confidence.Valid() {
				return fmt.Errorf("%s: invalid binding target %+v", b.Path, t.Ref)
			}
		}
	}
	return ctx.Err()
}

func inSource(span Span, source []byte) bool {
	return span.Start >= 0 && span.End >= span.Start && span.End <= len(source)
}

func (x *Result) validLocation(loc *SourceLocation) bool {
	if loc == nil {
		return true
	}
	f, ok := x.Files[loc.Path]
	return ok && inSource(loc.Span, f.Source)
}

func (x *Result) validRef(ref Ref) bool {
	f, ok := x.Files[ref.Path]
	switch ref.Provenance {
	case documentNode:
		return ok && ref == DocumentRef(ref.Path)
	case declarationNode:
		return ok && ref.Key == "" && ref.Declaration >= 0 && ref.Declaration < len(f.Declarations)
	case syntheticNode:
		return ref.Key != "" && (ref.Path == "" && ref.Declaration == 0 || ok && ref.Declaration == -1)
	}
	return false
}

func (x *Result) verifyOccurrence(f *Facts, o Occurrence) error {
	if !o.validSyntax(f) || o.Kind.OccurrenceKind() == "" || (o.Kind == pkg.UsesResource) != (o.Form == pkg.UsesResource) || o.Owner < -1 || o.Owner >= len(f.Declarations) {
		return fmt.Errorf("invalid syntax or owner")
	}
	if o.Kind == pkg.Decorates && (o.Decorated < -1 || o.Decorated >= len(f.Declarations)) {
		return fmt.Errorf("invalid decorated declaration %d", o.Decorated)
	}
	if o.Direct != nil {
		if _, ok := x.Nodes[*o.Direct]; !ok {
			return fmt.Errorf("invalid direct binding %+v", *o.Direct)
		}
	}
	_, _, span := o.Syntax(*f)
	for _, id := range o.Edges {
		if id < 0 || id >= len(x.Edges) {
			return fmt.Errorf("invalid edge ID %d", id)
		}
		e := x.Edges[id]
		if e.Path != f.Path || e.Span != span || e.Source != SourceRef(f.Path, o.Owner) || e.RelationKind != o.Kind && !(e.RelationKind == DecoratorBinding && o.Kind == pkg.Decorates) {
			return fmt.Errorf("mismatched edge %d", id)
		}
	}
	return nil
}
