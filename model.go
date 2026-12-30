package codegraph

import (
	"fmt"

	"github.com/compforge/codegraph/internal/ir"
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
	LocatedIn   = pkg.LocatedIn
	InNamespace = pkg.InNamespace
	Encloses    = pkg.Encloses
	Contains    = pkg.Contains
	Declares    = pkg.Declares
	DependsOn   = pkg.DependsOn
	Imports     = pkg.Imports
	Calls       = pkg.Calls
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
