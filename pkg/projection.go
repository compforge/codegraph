package pkg

// Projection kinds belong to a single level. They never add labels to the
// published graph or change the material tags used for admission.
type SymbolKind string
type SymbolRelationKind string
type DocumentKind string
type DocumentRelationKind string
type DirectoryKind string
type DirectoryRelationKind string

const (
	SymbolStruct                               = SymbolKind(Struct)
	SymbolInterface                            = SymbolKind(Interface)
	SymbolField                                = SymbolKind(Field)
	SymbolMethod                               = SymbolKind(Method)
	SymbolFunction                             = SymbolKind(Function)
	SymbolType                                 = SymbolKind(Type)
	SymbolTypeAlias                            = SymbolKind(TypeAlias)
	SymbolClass                                = SymbolKind(Class)
	SymbolConstructor                          = SymbolKind(Constructor)
	SymbolVariable                             = SymbolKind(Variable)
	SymbolConstant                             = SymbolKind(Constant)
	SymbolModule                               = SymbolKind(Module)
	SymbolPackage                              = SymbolKind(Package)
	SymbolEnum                                 = SymbolKind(Enum)
	SymbolRecord                               = SymbolKind(Record)
	SymbolNamespace                            = SymbolKind(Namespace)
	SymbolProperty                             = SymbolKind(Property)
	SymbolTrait                                = SymbolKind(Trait)
	SymbolMacro                                = SymbolKind(Macro)
	SymbolUnion                                = SymbolKind(Union)
	SymbolCalls                                = SymbolRelationKind(Calls)
	SymbolReads                                = SymbolRelationKind(Reads)
	SymbolWrites                               = SymbolRelationKind(Writes)
	SymbolUsesType                             = SymbolRelationKind(UsesType)
	SymbolCaptures                             = SymbolRelationKind(Captures)
	SymbolExtends                              = SymbolRelationKind(Extends)
	SymbolImplements                           = SymbolRelationKind(Implements)
	SymbolOverrides                            = SymbolRelationKind(Overrides)
	SymbolContains                             = SymbolRelationKind(Contains)
	SymbolEncloses                             = SymbolRelationKind(Encloses)
	SymbolDependsOn      SymbolRelationKind    = "depends_on"
	DocumentFile         DocumentKind          = "file"
	DocumentGitlink      DocumentKind          = "gitlink"
	DocumentSymlink      DocumentKind          = "symlink"
	DocumentDependsOn    DocumentRelationKind  = "depends_on"
	DocumentLinksTo                            = DocumentRelationKind(LinksTo)
	DirectoryVertex                            = DirectoryKind(DirectoryNodeKind)
	DirectoryDependsOn   DirectoryRelationKind = "depends_on"
	DirectoryInDirectory                       = DirectoryRelationKind(InDirectory)
)

// Projection and its vertices retain the source publication's identity.
type Projection[N, R ~string] struct {
	Snapshot string             `json:"snapshot"`
	Nodes    []ProjectedNode[N] `json:"nodes"`
	Edges    []ProjectedEdge[R] `json:"edges"`
}

type ProjectedNode[N ~string] struct {
	ID   string `json:"id"`
	Kind N      `json:"kind"`
}

// ProjectedEdge groups proofs by ordered endpoints and relation kind.
// Each path contains the original relations in source-to-target order.
type ProjectedEdge[R ~string] struct {
	Source string       `json:"source"`
	Target string       `json:"target"`
	Kind   R            `json:"kind"`
	Paths  [][]Relation `json:"paths"`
}
