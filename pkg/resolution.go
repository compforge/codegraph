package pkg

// TargetOrigin describes the boundary proved for one source use.
type TargetOrigin string

const (
	OriginRepository TargetOrigin = "repository"
	OriginExternal   TargetOrigin = "external"
	OriginBuiltin    TargetOrigin = "builtin"
	OriginUnknown    TargetOrigin = "unknown"
)

func (o TargetOrigin) OutsideRepository() bool {
	return o == OriginExternal || o == OriginBuiltin
}

// ResolutionStatus describes target selection, independently of proof confidence.
type ResolutionStatus string

const (
	StatusResolved    ResolutionStatus = "resolved"
	StatusAmbiguous   ResolutionStatus = "ambiguous"
	StatusDynamic     ResolutionStatus = "dynamic"
	StatusUnsupported ResolutionStatus = "unsupported"
	StatusUnresolved  ResolutionStatus = "unresolved"
)

// Resolution records what is known at the repository boundary. An external
// use can be resolved to that boundary without loading its declaration.
type Resolution struct {
	Origin TargetOrigin     `json:"origin,omitempty"`
	Status ResolutionStatus `json:"status,omitempty"`
}

// ResolutionCount counts uses once, even when several proofs support a target.
type ResolutionCount struct {
	Resolution
	Count         int
	CrossDocument int
}
