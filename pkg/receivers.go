package pkg

import "context"

// MemberSite locates one property access. Both half-open ranges are UTF-8
// byte offsets into sources[Path]. StartByte and EndByte cover the name.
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

// ReceiverType supplies one proof per site. MemberOrigin (builtin or external)
// proves only the selected member, with Method distinguishing dispatch from
// a property read. Alternatively supply a builtin receiver type, or an
// admitted class declaration. For factory calls also supply the imported
// function returning that class.
// Locations cover declaration names. CalleeEndByte ends the identifier
// starting at MemberSite.ReceiverStartByte.
type ReceiverType struct {
	MemberOrigin    TargetOrigin
	Method          bool
	Builtin         string
	Class, Function Location
	CalleeEndByte   int
}

// ReceiverProvider checks unresolved members against the current admitted
// sources. Inputs are read-only. Report only proven sites. Builtins are
// "string", "number", "boolean" or "?[]" (unknown element).
// Providers must be safe to reuse across concurrent builds.
type ReceiverProvider func(ctx context.Context, project ReceiverProject, sites []MemberSite) (map[MemberSite]ReceiverType, error)
