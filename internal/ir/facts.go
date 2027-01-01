package ir

import "github.com/compforge/codegraph/pkg"

type Span struct{ Start, End int }

type Declaration struct {
	Name, QualifiedName, Kind string
	// Entrypoint is recognized by language rules, independently of consumer policy.
	Entrypoint bool
	// ImmutableBinding rules out rebinding the name, not mutation of its object.
	ImmutableBinding bool
	// Callable records an upstream signature on a function-valued declaration.
	Callable bool
	// A write to this method replaces the function stored on the receiver.
	// Accessor assignments instead invoke the setter.
	ReplaceableMethod bool
	// NameSpan preserves the identifier capture separately from the declaration.
	// A zero span means the extractor did not supply a name location.
	NameSpan Span
	// SignatureSpan is the declaration header without its implementation body.
	SignatureSpan Span
	// Accessor distinguishes property reads and writes from method calls.
	Accessor string
	// Parent is the enclosing declaration index, or -1 for a file-level declaration.
	Parent int
	// Receiver is an explicit nonlexical member owner, bound by the language adapter.
	Receiver string
	// Container captures grammar-owned lexical ownership, including anonymous
	// struct members whose field/variable owner does not introduce a scope.
	Container     string
	ContainerSpan Span
	// Extension is detached evidence interpreted only by the owning language.
	Extension Extension
	Span
	Comments      []Comment
	Documentation []Documentation
}

// IsCallable identifies declaration boundaries shared by capture analysis and publication.
func (d Declaration) IsCallable() bool {
	return d.Callable || d.Kind == "function" || d.Kind == "method" || d.Kind == "constructor"
}

// Documentation is an exact source fragment attached to a declaration.
// Text retains comment delimiters or string syntax; consumers own rendering.
type Documentation struct {
	Text string
	Span
}

type Comment struct {
	Kind, Text string
	Span
}

// ImportBinding distinguishes imported names from the local names they bind.
type ImportBinding struct {
	Name, Local        string
	Form               string
	ReExport           bool
	TypeOnly           bool
	ItemSpan, NameSpan Span
	Span               // complete statement, for lexical scope and shadow checks
}

type Import struct {
	// Form describes a statement with no individual bindings. Otherwise
	// each binding records its own form, including mixed import clauses.
	Form        string
	Alias, Path string
	From        string
	Relative    int
	// Binding is the name the import introduces in this lexical scope.
	Binding string
	// Names are the imported names before caller aliases; empty means the whole
	// module is imported. Bindings retain per-name aliases for resolution.
	Names    []string
	Bindings []ImportBinding
	Span
}

// CallTarget is a detached syntax hypothesis, not a runtime dispatch result.
type CallTarget struct {
	NameSpan Span // source of a callable alias or receiver initializer
	// Annotation locates the source of the receiver type, such as a parameter type or constructor.
	Annotation                 Span
	Name, ReceiverType, Module string
	Kind, Basis                string
}

type Call struct {
	// One-based positions in Facts.References, zero if no unique token.
	// For api.save(), the callee is save and the receiver is api.
	CalleeReference, ReceiverReference int
	// TypeArguments holds source ranges of explicit type operands, before substitution.
	TypeArguments []Span
	// NameSpan is the callee token supplied by the parser, including for nested calls.
	NameSpan Span
	// CalleeExpression identifies a computed function value with no single callee token.
	CalleeExpression Span
	Name, Receiver   string
	Span
	// Blocked excludes the static-function path; Targets may still carry dispatch candidates.
	// A computed receiver can have a different origin from its lexical root.
	ComputedReceiver bool
	Blocked          bool
	Builtin          bool
	Imported         bool
	Targets          []CallTarget
	Extension        Extension
}

// Reference is a lexical identifier use, independently of whether a target exists.
type Reference struct {
	// Kind is a public operation or an intermediate use kind awaiting refinement.
	// Empty remains accepted for cached ordinary name uses; Decorated identifies a modifier target.
	Kind           pkg.RelationKind
	Decorated      int
	Name, Receiver string
	// BindingRoot identifies a lexical root for compound expressions whose
	// source occurrence has no simple name and receiver.
	BindingRoot string
	// Extension carries language-owned evidence for this use.
	Extension Extension
	// TypeQuery looks up a value in a type position, as in TypeScript typeof f.
	TypeQuery     bool
	TypeQualifier bool // Non-terminal segment of a qualified type name.
	AliasTarget   bool // The complete RHS is this named type, with no type arguments.
	// Member distinguishes selectors from bare identifiers, even without type hints.
	Member           bool
	ComputedReceiver bool
	Span
	Owner int // enclosing declaration, -1 for the file
}

// TypeRelation records an explicit base/interface name before scope binding.
type TypeRelation struct {
	Space                     BindingSpace
	Owner                     int
	Blocked                   bool
	Name, Module, Kind, Basis string
	Operand                   Span // name token within an applied or qualified base
	Span
}

// Callable is a lexical imported identity or an unshadowed global.
type Callable struct{ Module, Name string }

// Invocation adds argument syntax and lexical identity to a call.
// Tagged templates have a Call but no Invocation, so the two slices need not align.
type Invocation struct {
	Ordinal     int // index in Facts.Calls
	Owner       int
	Target      *Callable
	Constructor bool
	Arguments   []Argument
}

type Argument struct {
	Spread    bool
	Text      string
	Literal   *string
	ModuleURL bool
	Span
}

// ResourceReference is derived per build from explicit API semantics.
type ResourceReference struct {
	Name, Receiver, Expression, Path, Basis string
	Span
	Owner int
}

// PredeclaredNames defers uses until the visible declarations are known.
// Shadows holds ordinals into this document's declarations, never bindings
// to another document.
// +link=component://docs/frontend/go.md#引用与类型线索
type PredeclaredNames struct {
	Uses    []Reference
	Shadows []int
}

type Facts struct {
	Path, Package, Language string
	Symlink                 string
	Gitlink                 string
	Manifest                *Manifest
	ImportConfig            *ImportConfig
	Lexical                 *SymbolTable
	StructuredFlow          StructuredFlow
	Values                  *ValueFlow
	MemberReceivers         map[Span]Span // Member name token to its immediate receiver.
	Namespace               *NamespaceDeclaration
	Source                  []byte
	LineStarts              []int
	Declarations            []Declaration
	DeclarationGroups       [][]int
	Imports                 []Import
	Calls                   []Call
	References              []Reference
	Predeclared             *PredeclaredNames
	localNames              map[Span]int
	TypeRelations           []TypeRelation
	ResourceReferences      []ResourceReference
	Invocations             []Invocation
	Issues                  []Issue
	ExportItems             []ExportItem
	// Statements preserve statement order and scope; their
	// bounded expression vocabulary supports producer-side dependency exploration.
	Statements []Statement
}

// MaterialBytes measures the original document payload, excluding derived facts.
func (f *Facts) MaterialBytes() int64 {
	return int64(len(f.Source) + len(f.Symlink) + len(f.Gitlink))
}

// +link=component://docs/ir/README.md#事实的生命周期
func (f Facts) resolutionFacts() Facts {
	return Facts{
		Path: f.Path, Language: f.Language, Symlink: f.Symlink, Gitlink: f.Gitlink,
		Source: f.Source, LineStarts: f.LineStarts, Manifest: f.Manifest,
		Declarations: f.Declarations, DeclarationGroups: f.DeclarationGroups,
		Calls: f.Calls, References: f.References, TypeRelations: f.TypeRelations,
		ResourceReferences: f.ResourceReferences, Values: resolutionValues(f.Values),
	}
}

type Issue struct {
	Code, Message     string
	Subject, Relation string
	Span
}

// Extension is immutable evidence interpreted only by its owning language adapter.
type Extension interface{ Language() string }

type Statement struct {
	Span
	Kind, Name    string
	NameSpan      Span
	Line          int
	Imports       []Import
	Target, Value Expression
	Prelude       []Expression
	Body, Else    []Statement
}

type Expression struct {
	Span
	Kind, Text string
	Children   []Expression
}

// LineStarts maps byte offsets to lines in the original document.
func LineStarts(source []byte) []int {
	starts := []int{0}
	for i, b := range source {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}
