package ir

// ControlFlow contains independent entries for the module and its nested
// definitions. Each body owns a contiguous range starting at its entry.
// Within a body, only edges determine execution order.
type ControlFlow struct {
	Functions map[Span]FunctionSummary // declaration name or inline callback span → reachable result operands
	Entries   []int
	Blocks    []BasicBlock
	Exit      int                // normal file exit, or -1 when all paths terminate
	Operands  map[Span]ValueExpr // runtime operands required by guards
}

// FunctionSummary describes value-producing exits for one callable. Inference
// solves their joint type at ResultKey, independently of the callable value.
type FunctionSummary struct {
	Returns []Span
	// A declared result owns type inference but does not hide the returned value.
	DeclaredResult bool
	// MayOmitValue includes reachable fallthrough, bare and nullish returns.
	MayOmitValue bool
	Async        bool
}

type BasicBlock struct {
	Successors []FlowEdge
	Accesses   []FlowAccess
	// Unknown transfers always clear guards. A known write set limits
	// the invalidation of definitions to those names.
	Barrier       FlowBarrier
	UnknownWrites []FlowVariable
}

type FlowBarrier uint8

const (
	NoBarrier FlowBarrier = iota
	InvalidateWrites
	InvalidateAll
)

// Truth describes the condition result. The signed predicate accounts
// for negation. An empty condition is an unconditional transfer.
type FlowEdge struct {
	To        int
	Condition Span
	Guard     *Guard
	Truth     bool
}

// FlowVariable is local to one execution. Scope distinguishes lexical
// bindings that coexist within the same execution, such as block locals.
type FlowVariable struct {
	Name  string
	Scope int
}

// A guard relates a predicate to the storage tested by this branch.
// Operand identifies a call, class or constant expression before name and type binding.
type Guard struct {
	AfterCall *ReturnGuard
	Variable  FlowVariable
	Operand   Span
	Dispatch  *FlowSwitch // ordered labels must all bind before refining the selector
	Predicate
}

// ReturnGuard defers a statement's argument test until the callable
// selects the asserted slot. An ordinary call contributes no guard.
type ReturnGuard struct {
	Call Span
	Slot int
}

type Literal struct {
	Kind, Value string
}

// GuardedEntries selects whole bodies after demand pruning. An unguarded
// predecessor inside a selected body must still participate in the join.
func (f *ControlFlow) GuardedEntries() []int {
	var entries []int
	for i, start := range f.Entries {
		end := len(f.Blocks)
		if i+1 < len(f.Entries) {
			end = f.Entries[i+1]
		}
		if hasGuards(f.Blocks[start:end]) {
			entries = append(entries, start)
		}
	}
	return entries
}

func (f *ControlFlow) HasGuards() bool { return hasGuards(f.Blocks) }

func hasGuards(blocks []BasicBlock) bool {
	for _, block := range blocks {
		for _, edge := range block.Successors {
			if edge.Guard != nil {
				return true
			}
		}
	}
	return false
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
	StoreMember // invalidate member predicates without rebinding the local
	// CaptureName occurs at closure creation. Span identifies the deferred
	// read in the other body, which retains its own independent LoadName.
	CaptureName
	// An argument may become a member store after callable binding.
	CallArgumentSite
)

func (f *ControlFlow) Entry() int {
	at := f.block()
	f.Entries = append(f.Entries, at)
	return at
}

func (f *ControlFlow) block() int {
	f.Blocks = append(f.Blocks, BasicBlock{})
	return len(f.Blocks) - 1
}

func (f *ControlFlow) Next(from int) int {
	to := f.block()
	f.Connect(from, to)
	return to
}

func (f *ControlFlow) Connect(from, to int) {
	if from >= 0 {
		f.Blocks[from].Successors = append(f.Blocks[from].Successors, FlowEdge{To: to})
	}
}

// Split records both polarities, including when the source negates the test.
// Each edge owns its guard so binding never mutates detached file facts.
func (f *ControlFlow) Split(at int, condition Span, guard *Guard, positive bool) (int, int) {
	yes := FlowEdge{Condition: condition, Truth: true}
	no := FlowEdge{Condition: condition}
	if guard != nil {
		left, right := *guard, *guard
		left.Positive, right.Positive = positive, !positive
		yes.Guard, no.Guard = &left, &right
	}
	return f.Branch(at, yes), f.Branch(at, no)
}

// Branch creates a distinct successor for a single dispatch edge.
func (f *ControlFlow) Branch(at int, edge FlowEdge) int {
	edge.To = f.block()
	f.Blocks[at].Successors = append(f.Blocks[at].Successors, edge)
	return edge.To
}

// A terminated arm (-1) does not contribute an incoming path.
func (f *ControlFlow) Join(left, right int) int {
	if left < 0 {
		return right
	}
	if right < 0 {
		return left
	}
	to := f.Next(left)
	f.Connect(right, to)
	return to
}

func (f *ControlFlow) Access(at int, variable FlowVariable, site Span, kind AccessKind) {
	block := &f.Blocks[at]
	block.Accesses = append(block.Accesses, FlowAccess{Variable: variable, Span: site, Kind: kind})
}

func (g *Graph) ChargeFlow(n int) error {
	if limit := g.Index.limits.FlowSteps; limit > 0 && n > limit-g.FlowSteps {
		return &LimitError{"FlowSteps", g.FlowSteps, n, limit}
	}
	g.FlowSteps += n
	return nil
}
