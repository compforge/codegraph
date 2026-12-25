package ir

// CallPlan preserves the evaluation order and document partition of one
// compilation unit. It contains neither executable passes nor adapter state.
type CallPlan struct {
	Name     string
	Paths    []string
	Strategy CallStrategy
}

// CallStrategy selects a fixed sequence of operations over detached inputs.
type CallStrategy uint8

const (
	NoCalls CallStrategy = iota
	GoCalls
	ModuleCalls
	ECMACalls
)
