package ir

// MemberFlow indexes reachable loads of locals with field writes. One
// predecessor index serves all requested keys, including spread reads.
type MemberFlow struct {
	// Effects holds instantiated argument writes in this compilation only.
	Effects map[Span]MemberWrite
	// Groups is a coarse filter. Only matching reaching definitions prove identity.
	Groups map[FlowVariable]*ReceiverGroup
	// Copies maps a definition to its source load. A zero span denotes a choice.
	Copies       map[Span]Span
	Loads        map[Span]FlowPoint
	Predecessors [][]int
}

// ParameterWrite describes an unconditional store of one parameter into
// a field of another. Slots are zero-based and local to the signature.
type ParameterWrite struct {
	Receiver, Value int
	Name            string
}

type CallArgument struct {
	Call     Span
	Captured bool
}

// MemberWrite identifies the receiver load before the right operand executes.
type MemberWrite struct {
	// Elements describes an insertion. A non-nil empty slice blocks
	// element inference for mutations without known contributions.
	Elements []ArrayElement
	Receiver Span
	Source   Span
	Name     string
	Captured bool
}

// ReceiverGroup shares reachable keys across possibly aliased locals.
type ReceiverGroup struct {
	Elements bool
	Keys     map[string]bool
	Aliased  bool
	Captured bool
}

type FlowPoint struct {
	Block, Offset int
}

// MemberSources supplements a property declaration with values observed
// at a particular read. Initial includes the value before any mutation.
// An empty set without Initial is an unmodeled write.
type MemberSources struct {
	Path    string
	Sites   []Span
	Initial bool
	// Prior retains the source state captured by a spread on unmodified paths.
	Prior *MemberSources
}
