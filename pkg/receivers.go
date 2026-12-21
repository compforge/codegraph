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
// Imports maps a document and module specifier to the sole exact target.
// An empty target forbids assuming a resolution for that specifier.
type ReceiverProject struct {
	Sources map[string]string
	Imports map[string]map[string]string
}

// ReceiverProvider checks unresolved members against the current admitted
// sources. Inputs are read-only. Report only proven sites, using declaration
// references "string", "number", "boolean" or "?[]" (unknown element).
// Providers must be safe to reuse across concurrent builds.
type ReceiverProvider func(ctx context.Context, project ReceiverProject, sites []MemberSite) (map[MemberSite]string, error)
