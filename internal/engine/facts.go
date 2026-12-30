package engine

import (
	"fmt"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Facts owns the complete immutable extraction artifact for one document
// version for graph production. Graph consumers read Node and Relation values;
// Facts are inputs for dependency exploration, resolution and Batch.Add.
// Copying it shares immutable material, including language-specific
// evidence needed for binding. Exported fields are detached inspection views:
// changing them does not change what Batch.Add consumes. Use View for a fresh
// projection. Only extraction APIs can produce valid Facts.
type Facts struct {
	raw                     *ir.Facts
	Path, Package, Language string
	// Symlink and Gitlink retain the raw target or pinned commit for link documents.
	Symlink       string
	Gitlink       string
	Manifest      *pkg.Manifest
	Declarations  []FactDeclaration
	Imports       []FactImport
	Calls         []FactCall
	References    []FactReference
	TypeRelations []FactTypeRelation
	Invocations   []FactInvocation
	Issues        []pkg.Diagnostic
	// Exports maps explicit public names to local declarations or imported bindings.
	// Cross-module re-exports are recorded on Imports.Bindings.
	Exports     map[string]string
	ExportItems []FactExport
	// Statements preserve execution order and scope with a bounded expression
	// vocabulary, for producer-side dependency resolution; the graph model never
	// depends on statement-level facts. Captured for Python sources today,
	// empty for languages where statement capture is not implemented.
	Statements []Statement
}

// Statement preserves execution order and scope without evaluating code.
// Kind values are syntax categories projected by the language adapter.
type Statement struct {
	Kind, Name    string
	Line          int // One-based source line.
	Imports       []FactImport
	Target, Value Expression
	Prelude       []Expression
	Body, Else    []Statement
}

type Expression struct {
	Kind, Text string
	Children   []Expression
}

type FactDeclaration struct {
	Name, QualifiedName string
	Kind                pkg.NodeKind
	Location            pkg.Location
	NameLocation        *pkg.Location
	Signature           string
	SignatureLocation   *pkg.Location
	Markers             []pkg.Marker
	Documentation       []pkg.Documentation
}

type FactImport struct {
	// Dynamic means Path is unevaluated source text, not a module specifier.
	Dynamic           bool
	Alias, Path, From string
	Relative          int
	// Binding is the name the import introduces in this lexical scope.
	Binding string
	// Names are the imported names before caller aliases; empty means the
	// whole module is imported.
	Names    []string
	Bindings []FactImportBinding
	Location pkg.Location
}

// FactImportBinding preserves a source name, its local alias and its statement scope.
type FactImportBinding struct {
	Name, Local                string
	Namespace, ReExport        bool
	TypeOnly                   bool
	ItemLocation, NameLocation *pkg.Location
	Location                   pkg.Location
}

// FactReference records one identifier use. Owner indexes Declarations, or is
// -1 for file scope. A missing target does not discard the lexical fact.
type FactReference struct {
	Kind pkg.ReferenceKind
	// Decorated is set for DecoratorReference and indexes Declarations.
	Decorated      int
	Name, Receiver string
	Location       pkg.Location
	Owner          int
}

// FactCallTarget records a syntax-based callable candidate before graph binding.
// Kind describes the callable form; a Constructor candidate names the class before dispatch.
// Module is a source import qualifier, not a fetched dependency identity.
type FactCallTarget struct {
	Name, ReceiverType, Module string
	Kind                       pkg.NodeKind
	Basis                      string
}

// FactTypeRelation records explicit inheritance/interface syntax. Owner indexes
// Declarations; Name and Module retain the unbound source spelling.
type FactTypeRelation struct {
	Blocked      bool
	Owner        int
	Name, Module string
	Kind         pkg.RelationKind
	Basis        string
	Location     pkg.Location
}

// FactExport preserves an explicit local export independently of its target.
type FactExport struct {
	Name, Local  string
	Location     pkg.Location
	NameLocation *pkg.Location
	TypeOnly     bool
}

// Callable identifies an imported member, or an unshadowed global when Module is empty.
type Callable struct{ Module, Name string }

// FactInvocation exposes detached, shallow arguments for producer-side exploration.
// Target is absent when lexical binding cannot establish API identity.
type FactInvocation struct {
	Name, Receiver string
	Target         *Callable
	Constructor    bool
	Arguments      []FactArgument
	Location       pkg.Location
	Owner          int
}

type FactArgument struct {
	Spread    bool
	Text      string
	Literal   *string
	ModuleURL bool
	Location  pkg.Location
}

type FactCall struct {
	// TypeArguments are written argument ranges in source order. Go's single
	// bracket operand can still be an index until the callee is bound.
	TypeArguments []pkg.Location
	// NameLocation identifies the callee token within the whole call expression.
	NameLocation   *pkg.Location
	Name, Receiver string
	Location       pkg.Location
	// Blocked excludes the static-function path; Targets may still carry dispatch candidates.
	Blocked, Builtin bool
	Targets          []FactCallTarget
}

func projectFacts(f ir.Facts) (Facts, error) {
	source := f.SourceFile()
	out := Facts{raw: &f, Path: f.Path, Package: f.Package, Language: f.Language, Gitlink: f.Gitlink, Symlink: f.Symlink, Manifest: emission.Manifest(source)}
	for _, d := range f.Declarations {
		kind, err := declarationKind(d.Kind)
		if err != nil {
			return Facts{}, fmt.Errorf("%s: %w", f.Path, err)
		}
		decl := FactDeclaration{Name: d.Name, QualifiedName: d.QualifiedName, Kind: kind, Location: emission.Location(source, d.Span)}
		if d.SignatureSpan.End > d.SignatureSpan.Start {
			decl.Signature = string(f.Source[d.SignatureSpan.Start:d.SignatureSpan.End])
			decl.SignatureLocation = emission.LocationPtr(source, d.SignatureSpan)
		}
		if d.NameSpan.End > d.NameSpan.Start {
			decl.NameLocation = emission.LocationPtr(source, d.NameSpan)
		}
		for _, m := range d.Comments {
			decl.Markers = append(decl.Markers, pkg.Marker{Kind: pkg.MarkerKind(m.Kind), Text: m.Text, Location: emission.Location(source, m.Span)})
		}
		decl.Documentation = emission.Documentation(source, d.Documentation)
		out.Declarations = append(out.Declarations, decl)
	}
	imports := make([]FactImport, 0, len(f.Imports))
	byStart := map[int][]int{}
	for j, i := range f.Imports {
		byStart[i.Span.Start] = append(byStart[i.Span.Start], j)
		bindings := make([]FactImportBinding, 0, len(i.Bindings))
		for _, b := range i.Bindings {
			binding := FactImportBinding{Name: b.Name, Local: b.Local, Namespace: b.Form == ir.FormNamespace, ReExport: b.ReExport, TypeOnly: b.TypeOnly, Location: emission.Location(source, b.Span)}
			if b.ItemSpan.End > b.ItemSpan.Start {
				binding.ItemLocation = emission.LocationPtr(source, b.ItemSpan)
			}
			if b.NameSpan.End > b.NameSpan.Start {
				binding.NameLocation = emission.LocationPtr(source, b.NameSpan)
			}
			bindings = append(bindings, binding)
		}
		imports = append(imports, FactImport{Dynamic: i.Form == ir.FormDynamic, Bindings: bindings, Alias: i.Alias, Path: i.Path, From: i.From, Relative: i.Relative, Binding: i.Binding, Names: append([]string(nil), i.Names...), Location: emission.Location(source, i.Span)})
	}
	out.Imports = imports
	for _, s := range f.Statements {
		out.Statements = append(out.Statements, projectStatement(s, imports, byStart))
	}
	for _, e := range f.ExportItems {
		if ir.EnclosingDeclaration(f, e.Span) < 0 {
			if out.Exports == nil {
				out.Exports = map[string]string{}
			}
			out.Exports[e.Name] = e.Local
		}
		item := FactExport{Name: e.Name, Local: e.Local, Location: emission.Location(source, e.Span), TypeOnly: e.TypeOnly}
		if e.NameSpan.End > e.NameSpan.Start {
			item.NameLocation = emission.LocationPtr(source, e.NameSpan)
		}
		out.ExportItems = append(out.ExportItems, item)
	}
	for _, inv := range f.Invocations {
		call := &f.Calls[inv.Ordinal]
		item := FactInvocation{Name: call.Name, Receiver: call.Receiver, Constructor: inv.Constructor, Location: emission.Location(source, call.Span), Owner: inv.Owner}
		if inv.Target != nil {
			item.Target = &Callable{Module: inv.Target.Module, Name: inv.Target.Name}
		}
		for _, arg := range inv.Arguments {
			value := FactArgument{Spread: arg.Spread, Text: arg.Text, ModuleURL: arg.ModuleURL, Location: emission.Location(source, arg.Span)}
			if arg.Literal != nil {
				literal := *arg.Literal
				value.Literal = &literal
			}
			item.Arguments = append(item.Arguments, value)
		}
		out.Invocations = append(out.Invocations, item)
	}
	for _, c := range f.Calls {
		targets := make([]FactCallTarget, 0, len(c.Targets))
		for _, target := range c.Targets {
			kind := pkg.Function
			if target.Kind == "method" {
				kind = pkg.Method
			}
			if target.Kind == "constructor" {
				kind = pkg.Constructor
			}
			targets = append(targets, FactCallTarget{Name: target.Name, ReceiverType: target.ReceiverType, Module: target.Module, Kind: kind, Basis: target.Basis})
		}
		call := FactCall{Targets: targets, Name: c.Name, Receiver: c.Receiver, Location: emission.Location(source, c.Span), Blocked: c.Blocked, Builtin: c.Builtin}
		if c.NameSpan.End > c.NameSpan.Start {
			call.NameLocation = emission.LocationPtr(source, c.NameSpan)
		}
		for _, arg := range c.TypeArguments {
			call.TypeArguments = append(call.TypeArguments, emission.Location(source, arg))
		}
		out.Calls = append(out.Calls, call)
	}
	for _, r := range f.References {
		kind, decorated := pkg.SymbolReference, -1
		if r.Kind.IsPublic() {
			kind = pkg.ReferenceKind(r.Kind)
		}
		if kind == pkg.DecoratorReference {
			decorated = r.Decorated
		}
		out.References = append(out.References, FactReference{Kind: kind, Decorated: decorated, Name: r.Name, Receiver: r.Receiver, Location: emission.Location(source, r.Span), Owner: r.Owner})
	}
	for _, r := range f.TypeRelations {
		out.TypeRelations = append(out.TypeRelations, FactTypeRelation{Blocked: r.Blocked, Owner: r.Owner, Name: r.Name, Module: r.Module, Kind: pkg.RelationKind(r.Kind), Basis: r.Basis, Location: emission.Location(source, r.Span)})
	}
	for _, issue := range f.Issues {
		out.Issues = append(out.Issues, emission.ExtractionDiagnostic(f, issue))
	}
	return out, nil
}

func projectExpression(e ir.Expression) Expression {
	out := Expression{Kind: e.Kind, Text: e.Text}
	for _, child := range e.Children {
		out.Children = append(out.Children, projectExpression(child))
	}
	return out
}

func projectStatement(s ir.Statement, imports []FactImport, byStart map[int][]int) Statement {
	out := Statement{Kind: s.Kind, Name: s.Name, Line: s.Line, Target: projectExpression(s.Target), Value: projectExpression(s.Value)}
	// One statement can hold several imports sharing its start offset; attach
	// each projected import once.
	seen := map[int]bool{}
	for _, i := range s.Imports {
		for _, j := range byStart[i.Span.Start] {
			if !seen[j] {
				seen[j] = true
				out.Imports = append(out.Imports, imports[j])
			}
		}
	}
	for _, p := range s.Prelude {
		out.Prelude = append(out.Prelude, projectExpression(p))
	}
	for _, b := range s.Body {
		out.Body = append(out.Body, projectStatement(b, imports, byStart))
	}
	for _, e := range s.Else {
		out.Else = append(out.Else, projectStatement(e, imports, byStart))
	}
	return out
}

// View returns a fresh detached projection of the original extraction artifact.
func (f Facts) View() (Facts, error) {
	if f.raw == nil {
		return Facts{}, fmt.Errorf("facts must be produced by an Extractor")
	}
	return projectFacts(*f.raw)
}

// Key uses the original extraction input. Edits to the inspection view
// cannot change the material identity used by the batch.
func (f Facts) Key() MaterialKey {
	if f.raw == nil {
		return MaterialKey{}
	}
	return (Document{Path: f.raw.Path, Content: f.raw.Source, Gitlink: f.raw.Gitlink, Symlink: f.raw.Symlink}).Key()
}

// Digest identifies the material kind and payload independently of its path.
func (f Facts) Digest() [32]byte { return f.Key().Digest }

func declarationKind(kind string) (pkg.NodeKind, error) {
	if concrete := ir.ConcreteKind(kind); concrete != "" {
		return pkg.NodeKind(concrete), nil
	}
	return "", fmt.Errorf("unsupported declaration kind %q", kind)
}
