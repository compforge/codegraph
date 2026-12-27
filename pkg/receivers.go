package pkg

import "context"

// MemberSite locates a property access or a method contract. Both half-open ranges are UTF-8
// byte offsets into sources[Path]. StartByte and EndByte cover the name.
// For a method declaration the receiver range covers the final identifier
// of one extends or implements clause. Providers can omit these sites or
// return Method and the exact base Member after checking assignability.
type MemberSite struct {
	Path, Name                         string
	StartByte, EndByte                 int
	ReceiverStartByte, ReceiverEndByte int
}

// ReceiverProject contains the admitted sources and explicit import constraints.
// Workspace maps a manifest-backed package specifier to its admitted source.
// Imports constrains individual documents and takes precedence over Workspace.
// An empty target forbids assuming a resolution for that specifier.
type ReceiverProject struct {
	Sources   map[string]string
	Imports   map[string]map[string]string
	Workspace map[string]string
}

// ReceiverType supplies a proof for one use. Member identifies an exact
// declaration name in the admitted sources. Class may identify the receiver
// separately, including a derived class accessing a base member. A provider
// that supplies only Class requests ordinary member lookup. For a factory
// call, Function names the declaration and CalleeEndByte ends the full callee
// expression in the file containing that call, including for copied results.
// MemberOrigin and Builtin are alternatives for non-repository members.
type ReceiverType struct {
	MemberOrigin TargetOrigin
	Method       bool
	// CallableProperty proves an invocation of an outside function-valued
	// property at this site. It does not make the property a method.
	CallableProperty bool
	Builtin          string
	Class, Function  Location
	Member           Location
	CalleeEndByte    int
}

// ReceiverProvider checks unresolved members against the current admitted
// sources. Inputs are read-only. Report only proven sites. Builtins are
// "string", "number", "boolean" or "?[]" (unknown element).
// Providers must be safe to reuse across concurrent builds.
type ReceiverProvider func(ctx context.Context, project ReceiverProject, sites []MemberSite) (map[MemberSite]ReceiverType, error)
