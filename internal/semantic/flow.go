package semantic

// ControlFlow contains independent entries for the module and its nested
// definitions. Predecessors precede their successors in this acyclic graph.
// A block with no incoming edges starts with no inherited facts.
type ControlFlow struct {
	Blocks   []BasicBlock
	Exit     int                // normal file exit, or -1 when all paths terminate
	Operands map[Span]ValueExpr // runtime operands required by guards
}

type BasicBlock struct {
	Incoming []FlowEdge
	Accesses []FlowAccess
	// Unmodeled transfers invalidate guards. Only names that may have
	// been written lose their reaching definitions.
	Opaque        bool
	UnknownWrites []FlowVariable
}

// A guard attaches to the outcome that proves it, including the false
// edge of a negated test. An empty condition is an unconditional transfer.
type FlowEdge struct {
	From      int
	Condition Span
	Guard     *TypeGuard
	Truth     bool
}

// FlowVariable is local to one execution. Scope distinguishes lexical
// bindings that coexist within the same execution, such as block locals.
type FlowVariable struct {
	Name  string
	Scope int
}

// TypeGuard states that Variable holds an instance of the class value at Class.
type TypeGuard struct {
	Variable FlowVariable
	Class    Span
}

// FlowAccess records evaluation order within a block. Reads consume the
// current definitions and type proof. Writes replace both.
type FlowAccess struct {
	Span
	Variable FlowVariable
	Kind     AccessKind
}

type AccessKind uint8

const (
	LoadName AccessKind = iota
	StoreName
	DeleteName
)

func (f *ControlFlow) Block(in ...FlowEdge) int {
	f.Blocks = append(f.Blocks, BasicBlock{Incoming: in})
	return len(f.Blocks) - 1
}

// Split attaches the proof only to the edge on which the test succeeds.
func (f *ControlFlow) Split(at int, condition Span, guard *TypeGuard, positive bool) (int, int) {
	yes := FlowEdge{From: at, Condition: condition, Truth: true}
	no := FlowEdge{From: at, Condition: condition}
	if positive {
		yes.Guard = guard
	} else {
		no.Guard = guard
	}
	return f.Block(yes), f.Block(no)
}

// A terminated arm (-1) does not contribute an incoming path.
func (f *ControlFlow) Join(left, right int) int {
	if left < 0 {
		return right
	}
	if right < 0 {
		return left
	}
	return f.Block(FlowEdge{From: left}, FlowEdge{From: right})
}

func (f *ControlFlow) Access(at int, variable FlowVariable, site Span, kind AccessKind) {
	block := &f.Blocks[at]
	block.Accesses = append(block.Accesses, FlowAccess{Variable: variable, Span: site, Kind: kind})
}
