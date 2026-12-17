package semantic

// ControlFlow contains independent entries for the module and its nested
// definitions. Predecessors precede their successors in this acyclic graph.
// A block with no incoming edges starts with no inherited facts.
type ControlFlow struct {
	Blocks   []BasicBlock
	Operands map[Span]ValueExpr // runtime operands required by guards
}

type BasicBlock struct {
	Incoming []FlowEdge
	Accesses []FlowAccess
}

// A guard attaches to the outcome that proves it, including the false
// edge of a negated test. An empty condition is an unconditional transfer.
type FlowEdge struct {
	From      int
	Condition Span
	Guard     *TypeGuard
	Truth     bool
}

// TypeGuard states that Name holds an instance of the class value at Class.
type TypeGuard struct {
	Name  string
	Class Span
}

// FlowAccess records source order within one block. Reads identify uses
// that can consume a narrowed value. A write invalidates that proof.
type FlowAccess struct {
	Span
	Name  string
	Write bool
}
