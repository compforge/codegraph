package pkg

// Graph kinds belong to a single level. They never add labels to the
// published graph or change the material tags used for admission.
type SymbolKind string
type SymbolRelationKind string
type DocumentKind string
type DocumentRelationKind string
type DirectoryKind string
type DirectoryRelationKind string

const (
	SymbolStruct      = SymbolKind(Struct)
	SymbolInterface   = SymbolKind(Interface)
	SymbolField       = SymbolKind(Field)
	SymbolMethod      = SymbolKind(Method)
	SymbolFunction    = SymbolKind(Function)
	SymbolType        = SymbolKind(Type)
	SymbolTypeAlias   = SymbolKind(TypeAlias)
	SymbolClass       = SymbolKind(Class)
	SymbolConstructor = SymbolKind(Constructor)
	SymbolVariable    = SymbolKind(Variable)
	SymbolConstant    = SymbolKind(Constant)
	SymbolModule      = SymbolKind(Module)
	SymbolPackage     = SymbolKind(Package)
	SymbolEnum        = SymbolKind(Enum)
	SymbolRecord      = SymbolKind(Record)
	SymbolNamespace   = SymbolKind(Namespace)
	SymbolProperty    = SymbolKind(Property)
	SymbolTrait       = SymbolKind(Trait)
	SymbolMacro       = SymbolKind(Macro)
	SymbolUnion       = SymbolKind(Union)
	SymbolUses        = SymbolRelationKind(Uses)
	SymbolCalls       = SymbolRelationKind(Calls)
	SymbolReads       = SymbolRelationKind(Reads)
	SymbolWrites      = SymbolRelationKind(Writes)
	SymbolUsesType    = SymbolRelationKind(UsesType)
	SymbolAliases     = SymbolRelationKind(Aliases)
	SymbolCaptures    = SymbolRelationKind(Captures)
	SymbolExtends     = SymbolRelationKind(Extends)
	SymbolImplements  = SymbolRelationKind(Implements)
	SymbolOverrides   = SymbolRelationKind(Overrides)
	SymbolContains    = SymbolRelationKind(Contains)
	SymbolEncloses    = SymbolRelationKind(Encloses)

	DocumentFile      DocumentKind         = "file"
	DocumentGitlink   DocumentKind         = "gitlink"
	DocumentSymlink   DocumentKind         = "symlink"
	DocumentDependsOn DocumentRelationKind = DocumentRelationKind(DependsOn)
	DocumentLinksTo                        = DocumentRelationKind(LinksTo)

	DirectoryVertex                          = DirectoryKind(DirectoryNodeKind)
	DirectoryDependsOn DirectoryRelationKind = DirectoryRelationKind(DependsOn)
	DirectoryLocatedIn                       = DirectoryRelationKind(LocatedIn)
)
