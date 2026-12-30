package ir

// StructuredFlow retains evaluation order without parser nodes or CFG block IDs.
// The first body is the module. Other bodies have independent entries.
// +link=component://docs/compiler/analysis.md#结构化控制流
type StructuredFlow []FlowBody

type FlowBody struct {
	Actions        []FlowAction
	ResultSite     Span
	ResultOwner    int // Declaration ordinal for ResultSite, or -1 for an inline expression.
	DeclaredResult bool
	Async          bool
}

type FlowAction interface{ flowAction() }

func (FlowAssume) flowAction()       {}
func (FlowAccess) flowAction()       {}
func (FlowCall) flowAction()         {}
func (*FlowBranch) flowAction()      {}
func (*FlowLoop) flowAction()        {}
func (*FlowSwitch) flowAction()      {}
func (*FlowTry) flowAction()         {}
func (FlowJump) flowAction()         {}
func (FlowInvalidation) flowAction() {}

// FlowCall marks invocation after evaluating the callee and arguments.
// A proven write depends on bindings in the current compilation.
type FlowCall struct{ Span }

type FlowBranch struct {
	Condition *BranchCondition
	Yes, No   []FlowAction
}

// A leaf evaluates its actions before the test. A compound condition
// evaluates its right operand only along the non-short-circuit path.
type BranchCondition struct {
	Site        Span
	Actions     []FlowAction
	Test        *BranchTest
	Left, Right *BranchCondition
	Or, Negate  bool
}

type BranchTest struct {
	Guard   Guard
	Negate  bool
	Operand ValueExpr
}

// FlowAssume introduces a fact on a path already selected by dispatch.
// The source operand was evaluated before the new binding was installed.
type FlowAssume struct{ Test BranchTest }

// The adapter evaluates the selector once before entering the switch.
type FlowSwitch struct {
	Clauses []FlowClause
}

type FlowClause struct {
	Condition *BranchCondition // nil for default
	Body      []FlowAction
	Duplicate bool // repeated side-effect-free label, reachable only by fallthrough
}

type FlowLoop struct {
	Body, Update, Else []FlowAction
	Condition          *BranchCondition
	PostTest           bool
	Mode               LoopMode
}

type LoopMode uint8

const (
	ConditionalLoop LoopMode = iota
	AlwaysLoop
	NeverLoop
)

// Else runs only on normal completion of Body. Handlers are ordered.
// A typed filter may miss even when evaluating it requires no actions.
type FlowTry struct {
	Body, Else, Finally []FlowAction
	Handlers            []FlowHandler
	MatchSubgroups      bool // several handlers can run for disjoint parts of one exception
}

type FlowHandler struct {
	Filter, Body []FlowAction
	CatchAll     bool
}

type JumpKind uint8

const (
	Break JumpKind = iota
	Continue
	Return
	Throw
)

type FlowJump struct {
	Kind   JumpKind
	Result Span
}

type FlowInvalidation struct {
	Barrier FlowBarrier
	Writes  []FlowVariable
	MayJump bool
}
