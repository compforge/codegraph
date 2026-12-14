package codegraph

import "github.com/compforge/codegraph/pkg"

type SymbolKind = pkg.SymbolKind
type SymbolRelationKind = pkg.SymbolRelationKind
type DocumentKind = pkg.DocumentKind
type DocumentRelationKind = pkg.DocumentRelationKind
type DirectoryKind = pkg.DirectoryKind
type DirectoryRelationKind = pkg.DirectoryRelationKind

const (
	SymbolStruct         = pkg.SymbolStruct
	SymbolInterface      = pkg.SymbolInterface
	SymbolField          = pkg.SymbolField
	SymbolMethod         = pkg.SymbolMethod
	SymbolFunction       = pkg.SymbolFunction
	SymbolType           = pkg.SymbolType
	SymbolTypeAlias      = pkg.SymbolTypeAlias
	SymbolClass          = pkg.SymbolClass
	SymbolConstructor    = pkg.SymbolConstructor
	SymbolVariable       = pkg.SymbolVariable
	SymbolConstant       = pkg.SymbolConstant
	SymbolModule         = pkg.SymbolModule
	SymbolPackage        = pkg.SymbolPackage
	SymbolEnum           = pkg.SymbolEnum
	SymbolRecord         = pkg.SymbolRecord
	SymbolNamespace      = pkg.SymbolNamespace
	SymbolProperty       = pkg.SymbolProperty
	SymbolTrait          = pkg.SymbolTrait
	SymbolMacro          = pkg.SymbolMacro
	SymbolUnion          = pkg.SymbolUnion
	SymbolCalls          = pkg.SymbolCalls
	SymbolReads          = pkg.SymbolReads
	SymbolWrites         = pkg.SymbolWrites
	SymbolUsesType       = pkg.SymbolUsesType
	SymbolCaptures       = pkg.SymbolCaptures
	SymbolExtends        = pkg.SymbolExtends
	SymbolImplements     = pkg.SymbolImplements
	SymbolOverrides      = pkg.SymbolOverrides
	SymbolContains       = pkg.SymbolContains
	SymbolEncloses       = pkg.SymbolEncloses
	SymbolDependsOn      = pkg.SymbolDependsOn
	DocumentFile         = pkg.DocumentFile
	DocumentGitlink      = pkg.DocumentGitlink
	DocumentSymlink      = pkg.DocumentSymlink
	DocumentDependsOn    = pkg.DocumentDependsOn
	DocumentLinksTo      = pkg.DocumentLinksTo
	DirectoryVertex      = pkg.DirectoryVertex
	DirectoryDependsOn   = pkg.DirectoryDependsOn
	DirectoryInDirectory = pkg.DirectoryInDirectory
)

type SymbolGraph = pkg.Projection[SymbolKind, SymbolRelationKind]
type DocumentGraph = pkg.Projection[DocumentKind, DocumentRelationKind]
type DirectoryGraph = pkg.Projection[DirectoryKind, DirectoryRelationKind]
