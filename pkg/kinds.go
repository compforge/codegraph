package pkg

// Relation kinds describe semantic operations and occurrence binding.
const (
	BindsTo RelationKind = "binds_to"
	// Uses denotes a proven dependency whose operation has not been refined.
	// As a filter it also selects the concrete kinds recognized by IsUse.
	Uses         RelationKind = "uses"
	Reads        RelationKind = "reads"
	Writes       RelationKind = "writes"
	UsesType     RelationKind = "uses_type"
	Captures     RelationKind = "captures"
	UsesResource RelationKind = "uses_resource"
)

// Occurrence kinds support navigation without requiring an occurrence node for
// every dependency. Admission selects these independently of declarations.
const (
	CallSite     NodeKind = "CallSite"
	ReadSite     NodeKind = "ReadSite"
	WriteSite    NodeKind = "WriteSite"
	TypeUse      NodeKind = "TypeUse"
	CaptureSite  NodeKind = "CaptureSite"
	ResourceUse  NodeKind = "ResourceUse"
	DecoratorUse NodeKind = "DecoratorUse"
)

// IsOrganization reports a language-defined scope that may span files.
func (k NodeKind) IsOrganization() bool {
	return k == Module || k == Package || k == Namespace
}

// IsDeclaration includes named organizations. A specific node also needs
// a single source location to participate in the symbol graph.
func (k NodeKind) IsDeclaration() bool {
	switch k {
	case Struct, Interface, Field, Method, Function, Type, TypeAlias, Class, Constructor,
		Variable, Constant, Enum, Record, Property, Trait, Macro, Union:
		return true
	}
	return k.IsOrganization()
}

// IsSymbol is shared by source lookup, physical placement and level indexing.
// +link=component://docs/backend/kinds.md#nodekind-与-relationkind
func (n Node) IsSymbol() bool {
	return n.Location != nil && n.Kind.IsDeclaration()
}

// IsPublic reports membership in the graph vocabulary.
func (k NodeKind) IsPublic() bool {
	return k == DocumentNodeKind || k == DirectoryNodeKind || k == Import || k == Export ||
		k.IsDeclaration() || k.IsOccurrence()
}

// IsStructural separates physical location, contribution, lexical nesting
// and semantic membership from dependency traversal.
func (k RelationKind) IsStructural() bool {
	switch k {
	case LocatedIn, Declares, Encloses, Contains, InNamespace:
		return true
	}
	return false
}

func (k RelationKind) IsPublic() bool {
	switch k {
	case Imports, Exports, OccursIn, Aliases, LinksTo, Decorates, BindsTo:
		return true
	}
	return k.IsStructural() || k.IsDependency()
}

// IsDependency includes aggregated edges. An import requires a resolved
// file before it can establish a document dependency.
func (k RelationKind) IsDependency() bool {
	return k == DependsOn || k.IsUse()
}

// IsUse reports a direct semantic dependency, including a refined operation
// or contract. Module navigation and aggregate edges are separate.
func (k RelationKind) IsUse() bool {
	switch k {
	case Uses, Calls, Reads, Writes, UsesType, Captures, UsesResource, Extends, Implements, Overrides:
		return true
	}
	return false
}

func (k NodeKind) IsOccurrence() bool {
	switch k {
	case CallSite, ReadSite, WriteSite, TypeUse, CaptureSite, ResourceUse, DecoratorUse:
		return true
	}
	return false
}

// OccurrenceKind returns the source view for a semantic operation.
func (k RelationKind) OccurrenceKind() NodeKind {
	switch k {
	case Calls:
		return CallSite
	case Reads:
		return ReadSite
	case Writes:
		return WriteSite
	case UsesType, Extends, Implements:
		return TypeUse
	case Captures:
		return CaptureSite
	case UsesResource:
		return ResourceUse
	case Decorates:
		return DecoratorUse
	}
	return ""
}
