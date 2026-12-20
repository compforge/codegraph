package ir

// StructuredFlow retains evaluation order without parser nodes or CFG block IDs.
// The first body is the module. Other bodies have independent entries.
// +link=component://docs/analysis.md#结构化控制流
type StructuredFlow []FlowBody

type FlowBody struct {
	Actions        []FlowAction
	ResultSite     Span
	DeclaredResult bool
	Async          bool
}

type FlowAction interface{ flowAction() }

func (FlowAssume) flowAction()       {}
func (FlowAccess) flowAction()       {}
func (*FlowBranch) flowAction()      {}
func (*FlowLoop) flowAction()        {}
func (*FlowTry) flowAction()         {}
func (*FlowSwitch) flowAction()      {}
func (FlowJump) flowAction()         {}
func (FlowInvalidation) flowAction() {}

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

// The selector is evaluated once before dispatch. Tag identifies the
// tested storage. Dispatch can refine it only when all labels are proven constants.
type FlowSwitch struct {
	Site  Span
	Tag   *Guard
	Cases []SwitchCase
}

// A non-default case with no literal is a computed test. Its effects
// run only if the previous tests missed. Fallthrough is a language rule.
type SwitchCase struct {
	Site                 Span
	Value                Literal
	Kinds                RuntimeKinds // Categories matched when the selector is a runtime check.
	Evaluate, Body       []FlowAction
	Default, Fallthrough bool
}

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
