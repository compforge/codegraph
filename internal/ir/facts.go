package ir

import (
	"github.com/compforge/codegraph/pkg"
	canopy "m31labs.dev/canopy/pkg/facts"
)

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
	// Method retains detached signature facts for method contract resolution.
	Method *canopy.SignatureFact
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
	Name, Local         string
	Namespace, ReExport bool
	TypeOnly            bool
	ItemSpan, NameSpan  Span
	Span                // complete statement, for lexical scope and shadow checks
}

type Import struct {
	Dynamic     bool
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
	// TypeArguments holds source ranges of explicit type operands, before substitution.
	TypeArguments []Span
	// NameSpan is the callee token supplied by the parser, including for nested calls.
	NameSpan Span
	// CalleeExpression identifies a computed function value with no single callee token.
	CalleeExpression Span
	Name, Receiver   string
	Span
	// Blocked excludes the static-function path; Targets may still carry dispatch candidates.
	Blocked   bool
	Builtin   bool
	Imported  bool
	Targets   []CallTarget
	Extension Extension
}

// Reference is a lexical identifier use, independently of whether a target exists.
type Reference struct {
	// Kind is a public operation or an intermediate use kind awaiting lowering.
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
	// Member distinguishes selectors from bare identifiers, even without type hints.
	Member bool
	Span
	Owner int // enclosing declaration, -1 for the file
}

// TypeRelation records an explicit base/interface name before scope binding.
type TypeRelation struct {
	Space                     BindingSpace
	Owner                     int
	Blocked                   bool
	Name, Module, Kind, Basis string
	Span
}

// Callable is a lexical imported identity or an unshadowed global.
type Callable struct{ Module, Name string }

// Invocation keeps detached argument syntax and lexical identity, not API effects.
type Invocation struct {
	Name, Receiver string
	Target         *Callable
	Constructor    bool
	Arguments      []Argument
	Span
	Owner int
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

// ExternalUses belongs to one build. Source facts remain available for navigation
// and can be rebound when the caller supplies more modules.
type ExternalUses interface {
	Import(int) bool
	CallOrigin(Call) pkg.TargetOrigin
	ReferenceOrigin(Reference, bool) pkg.TargetOrigin
	TypeRelation(TypeRelation) bool
}

type ExternalImports map[int]bool

func (imports ExternalImports) Import(i int) bool { return imports[i] }

type Facts struct {
	External                ExternalUses
	Path, Package, Language string
	Symlink                 string
	Gitlink                 string
	Manifest                *Manifest
	ImportConfig            Extension // Format-specific facts used to resolve imports in a snapshot.
	Lexical                 *SymbolTable
	StructuredFlow          StructuredFlow
	Values                  *ValueFlow
	MemberReceivers         map[Span]Span // Member name token to its immediate receiver.
	PackageSpan             Span
	Source                  []byte
	LineStarts              []int
	Declarations            []Declaration
	DeclarationGroups       [][]int
	Imports                 []Import
	Calls                   []Call
	References              []Reference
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

type Issue struct {
	Code, Message     string
	Subject, Relation string
	Span
	Outline *OutlineCoverage
}

// OutlineCoverage is a detached receipt for the declaration query. Keeping
// this value independent of the parser makes cached facts safe to publish.
type OutlineCoverage struct {
	Symbols                    int    `json:"symbols"`
	OmittedNoName              int    `json:"omittedNoName,omitempty"`
	OmittedDuplicate           int    `json:"omittedDuplicate,omitempty"`
	OmittedNameConflict        int    `json:"omittedNameConflict,omitempty"`
	OmittedConflict            int    `json:"omittedConflict,omitempty"`
	OmittedOverlap             int    `json:"omittedOverlap,omitempty"`
	OmittedInvalidNameRange    int    `json:"omittedInvalidNameRange,omitempty"`
	OmittedMultipleDefinitions int    `json:"omittedMultipleDefinitions,omitempty"`
	OwnerRuleMisses            int    `json:"ownerRuleMisses,omitempty"`
	DeclineReason              string `json:"declineReason,omitempty"`
	Truncated                  bool   `json:"truncated,omitempty"`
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
