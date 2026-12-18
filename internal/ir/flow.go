package ir

// ControlFlow contains independent entries for the module and its nested
// definitions. Block numbers carry no execution order.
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
	Async   bool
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

// A guard attaches to the outcome that proves it, including the false
// edge of a negated test. An empty condition is an unconditional transfer.
type FlowEdge struct {
	To        int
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

// A class guard proves a concrete instance. A discriminant constrains the
// receiver at a later load, when its full type is available to inference.
type TypeGuard struct {
	Variable FlowVariable
	Class    Span
	Test     Discriminant
}

// Path is the static member path from a lexical binding to the union.
// An empty path refers to the binding itself.
type Discriminant struct {
	Path, Member string
	Value        Literal
	Exclude      bool
}

type Literal struct {
	Kind, Value string
}

func (f *ControlFlow) HasGuards() bool {
	for _, block := range f.Blocks {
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
	StoreMember // invalidate discriminants without rebinding the local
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

// Split also records the complement of an explicit discriminant test.
func (f *ControlFlow) Split(at int, condition Span, guard *TypeGuard, positive bool) (int, int) {
	yes := FlowEdge{To: f.block(), Condition: condition, Truth: true}
	no := FlowEdge{To: f.block(), Condition: condition}
	yes.Guard = guard
	if guard != nil && guard.Test.Member != "" {
		inverse := *guard
		inverse.Test.Exclude = !inverse.Test.Exclude
		no.Guard = &inverse
	}
	if !positive {
		yes.Guard, no.Guard = no.Guard, yes.Guard
	}
	f.Blocks[at].Successors = append(f.Blocks[at].Successors, yes, no)
	return yes.To, no.To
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

// LoopJumps collects abrupt exits for the innermost loop. The language
// decides where to resume iteration and which path executes a loop else.
type LoopJumps struct {
	breaks, continues []int
}

func (l *LoopJumps) Break(at int)    { l.breaks = append(l.breaks, at) }
func (l *LoopJumps) Continue(at int) { l.continues = append(l.continues, at) }

func (l *LoopJumps) Resume(f *ControlFlow, fallthroughBlock int) int {
	return f.merge(fallthroughBlock, l.continues)
}

func (l *LoopJumps) Exit(f *ControlFlow, normal int) int {
	return f.merge(normal, l.breaks)
}

func (f *ControlFlow) merge(at int, jumps []int) int {
	if len(jumps) == 0 {
		return at
	}
	to := f.Next(at)
	for _, from := range jumps {
		f.Connect(from, to)
	}
	return to
}

func (f *ControlFlow) Access(at int, variable FlowVariable, site Span, kind AccessKind) {
	block := &f.Blocks[at]
	block.Accesses = append(block.Accesses, FlowAccess{Variable: variable, Span: site, Kind: kind})
}

// Unknown keeps all possible continuations when an opaque statement may
// jump out of the loop or skip the rest of its body.
func (l *LoopJumps) Unknown(f *ControlFlow, at int) int {
	l.Break(at)
	l.Continue(at)
	return f.Next(at)
}

func (g *Graph) ChargeFlow(n int) error {
	if limit := g.Index.limits.FlowSteps; limit > 0 && n > limit-g.FlowSteps {
		return &LimitError{"FlowSteps", g.FlowSteps, n, limit}
	}
	g.FlowSteps += n
	return nil
}
