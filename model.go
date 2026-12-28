package codegraph

import (
	"fmt"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

// Component supplies the analysis inputs for a repository-relative root.
type Component = pkg.Component
type TypeScriptLibrary = pkg.TypeScriptLibrary
type TypeScriptDeclarations = pkg.TypeScriptDeclarations
type DeclarationMembers = pkg.DeclarationMembers
type DeclarationProjection = pkg.DeclarationProjection
type DeclarationSignature = pkg.DeclarationSignature
type DeclarationOption = pkg.DeclarationOption
type DeclarationParameter = pkg.DeclarationParameter
type DeclarationBinding = pkg.DeclarationBinding

type NodeKind = pkg.NodeKind

const (
	DocumentNodeKind  = pkg.DocumentNodeKind
	DirectoryNodeKind = pkg.DirectoryNodeKind
	Reference         = pkg.Reference
	Import            = pkg.Import
	Export            = pkg.Export
	Struct            = pkg.Struct
	Interface         = pkg.Interface
	Field             = pkg.Field
	Method            = pkg.Method
	Function          = pkg.Function
	Type              = pkg.Type
	TypeAlias         = pkg.TypeAlias
	Class             = pkg.Class
	Constructor       = pkg.Constructor
	Variable          = pkg.Variable
	Constant          = pkg.Constant
	Module            = pkg.Module
	Package           = pkg.Package
	Enum              = pkg.Enum
	Record            = pkg.Record
	Namespace         = pkg.Namespace
	Property          = pkg.Property
	Trait             = pkg.Trait
	Macro             = pkg.Macro
	Union             = pkg.Union
)

type Location = pkg.Location

type Node = pkg.Node

func cloneNode(n Node) Node {
	n.Tags = append([]Tag(nil), n.Tags...)
	n.Manifest = cloneManifest(n.Manifest)
	if n.Resource != nil {
		r := *n.Resource
		n.Resource = &r
	}
	if n.Binding != nil {
		b := *n.Binding
		n.Binding = &b
	}
	if n.Location != nil {
		loc := *n.Location
		n.Location = &loc
	}
	if n.NameLocation != nil {
		loc := *n.NameLocation
		n.NameLocation = &loc
	}
	if n.SignatureLocation != nil {
		loc := *n.SignatureLocation
		n.SignatureLocation = &loc
	}
	n.Markers = append([]Marker(nil), n.Markers...)
	n.Documentation = append([]Documentation(nil), n.Documentation...)
	return n
}

func declarationKind(kind string) (NodeKind, error) {
	if concrete := ir.ConcreteKind(kind); concrete != "" {
		return NodeKind(concrete), nil
	}
	return "", fmt.Errorf("unsupported declaration kind %q", kind)
}

type ResourceReference = pkg.ResourceReference

type ReferenceKind = pkg.ReferenceKind

const (
	CallReference      = pkg.CallReference
	SymbolReference    = pkg.SymbolReference
	BaseReference      = pkg.BaseReference
	InterfaceReference = pkg.InterfaceReference
	DecoratorReference = pkg.DecoratorReference
)

type ModuleBinding = pkg.ModuleBinding

type RelationKind = pkg.RelationKind

const (
	InDirectory = pkg.InDirectory
	InNamespace = pkg.InNamespace
	Encloses    = pkg.Encloses
	Contains    = pkg.Contains
	Declares    = pkg.Declares
	DependsOn   = pkg.DependsOn
	Imports     = pkg.Imports
	Calls       = pkg.Calls
	References  = pkg.References
	Extends     = pkg.Extends
	Implements  = pkg.Implements
	Overrides   = pkg.Overrides
	OccursIn    = pkg.OccursIn
	Aliases     = pkg.Aliases
	LinksTo     = pkg.LinksTo
	Exports     = pkg.Exports
	Decorates   = pkg.Decorates
)

type Confidence = pkg.Confidence

const (
	Exact       = pkg.Exact
	Constrained = pkg.Constrained
	Speculative = pkg.Speculative
)

type Evidence = pkg.Evidence

type Relation = pkg.Relation

type Path = pkg.Path

type Subgraph = pkg.Subgraph

// cloneRelation detaches both the proof list and optional supporting locations.
func cloneRelation(r Relation) Relation {
	r.SourceRelationIDs = append([]string(nil), r.SourceRelationIDs...)
	r.Evidence = append([]Evidence(nil), r.Evidence...)
	for i := range r.Evidence {
		if r.Evidence[i].Location != nil {
			loc := *r.Evidence[i].Location
			r.Evidence[i].Location = &loc
		}
	}
	return r
}

type DiagnosticSubject = pkg.DiagnosticSubject

const (
	DocumentSubject     = pkg.DocumentSubject
	DeclarationsSubject = pkg.DeclarationsSubject
	RelationsSubject    = pkg.RelationsSubject
	ContextSubject      = pkg.ContextSubject
	ResourcesSubject    = pkg.ResourcesSubject
)

type TargetOrigin = pkg.TargetOrigin
type ResolutionStatus = pkg.ResolutionStatus
type Resolution = pkg.Resolution
type ResolutionCount = pkg.ResolutionCount

const (
	OriginRepository  = pkg.OriginRepository
	OriginExternal    = pkg.OriginExternal
	OriginBuiltin     = pkg.OriginBuiltin
	OriginUnknown     = pkg.OriginUnknown
	StatusResolved    = pkg.StatusResolved
	StatusAmbiguous   = pkg.StatusAmbiguous
	StatusDynamic     = pkg.StatusDynamic
	StatusUnsupported = pkg.StatusUnsupported
	StatusUnresolved  = pkg.StatusUnresolved
)

type Diagnostic = pkg.Diagnostic
type AnalysisRemarks = pkg.AnalysisRemarks
type DiagnosticCategory = pkg.DiagnosticCategory

const (
	DiagnosticInternal    = pkg.DiagnosticInternal
	DiagnosticExternal    = pkg.DiagnosticExternal
	DiagnosticEnvironment = pkg.DiagnosticEnvironment
	DiagnosticDynamic     = pkg.DiagnosticDynamic
	DiagnosticUnsupported = pkg.DiagnosticUnsupported
	DiagnosticUnknown     = pkg.DiagnosticUnknown
)

type OutlineCoverage = pkg.OutlineCoverage

func cloneDiagnostics(in []Diagnostic) []Diagnostic {
	out := append([]Diagnostic(nil), in...)
	for i := range out {
		if out[i].Outline != nil {
			outline := *out[i].Outline
			out[i].Outline = &outline
		}
	}
	return out
}

type Documentation = pkg.Documentation

type MarkerKind = pkg.MarkerKind

const (
	Spec = pkg.Spec
	Case = pkg.Case
	Rule = pkg.Rule
	Link = pkg.Link
	Doc  = pkg.Doc
)

type Marker = pkg.Marker

type BuildReport = pkg.BuildReport

type MaterialReport = pkg.MaterialReport

// AnalysisLevel controls how much semantic information a build derives.
type AnalysisLevel = pkg.AnalysisLevel

const (
	O0 = pkg.O0 // Declaration structure.
	O1 = pkg.O1 // Dependencies, prioritizing cross-document targets.
	O2 = pkg.O2 // Full analysis and navigation (default).
)

type AnalysisReport = pkg.AnalysisReport

type SelectionReport = pkg.SelectionReport

type PublicationReport = pkg.PublicationReport

func cloneReport(r BuildReport) BuildReport {
	r.Analysis.Resolutions = append([]ResolutionCount(nil), r.Analysis.Resolutions...)
	r.Documents = append([]string(nil), r.Documents...)
	r.Diagnostics = cloneDiagnostics(r.Diagnostics)
	r.Remarks.Missed = cloneDiagnostics(r.Remarks.Missed)
	r.Remarks.Analysis = cloneDiagnostics(r.Remarks.Analysis)
	return r
}

const (
	Uses = pkg.Uses

	Reads = pkg.Reads

	Writes = pkg.Writes

	UsesType = pkg.UsesType

	Captures = pkg.Captures

	UsesResource = pkg.UsesResource

	CallSite = pkg.CallSite

	ReadSite = pkg.ReadSite

	WriteSite = pkg.WriteSite

	TypeUse = pkg.TypeUse

	CaptureSite = pkg.CaptureSite

	ResourceUse = pkg.ResourceUse

	DecoratorUse = pkg.DecoratorUse

	BindsTo = pkg.BindsTo
)

// DocumentID identifies a document node by its snapshot-relative logical path.
func DocumentID(name string) string { return emission.DocumentID(name) }
