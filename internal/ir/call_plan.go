package ir

// CallInputs belongs to the call resolution phase. Only detached operands
// and the operations that consume them cross the checkpoint.
type CallInputs struct {
	Plans   []CallPlan
	Checked CheckedCallInputs
	Modules ModuleCallInputs
}

type CallPlan struct {
	Name       string
	Paths      []string
	Operations []CallOperation
}

type CallOperation uint8

const (
	ResolveChecked CallOperation = iota + 1
	ResolveModule
	ResolveMutableMembers
	BindArguments
	BindInterfaceArguments
	DispatchInterfaces
	DispatchCallbacks
	DispatchValues
)

// +spec=A unit may stop after any stage. Each operation can consume only
// inputs established by preceding operations in this unit.
// +link=component://docs/pass.md#编译顺序
func (p CallPlan) Valid() bool {
	var previous CallOperation
	for _, op := range p.Operations {
		switch op {
		case ResolveChecked, ResolveModule, ResolveMutableMembers:
			if previous != 0 {
				return false
			}
		case BindArguments:
			if previous != ResolveChecked && previous != ResolveModule && previous != ResolveMutableMembers {
				return false
			}
		case BindInterfaceArguments:
			if previous != ResolveChecked {
				return false
			}
		case DispatchInterfaces:
			if previous != BindInterfaceArguments {
				return false
			}
		case DispatchCallbacks:
			if p.Operations[0] != ResolveChecked || (previous != BindArguments && previous != BindInterfaceArguments && previous != DispatchInterfaces) {
				return false
			}
		case DispatchValues:
			if previous != BindArguments {
				return false
			}
		default:
			return false
		}
		previous = op
	}
	return true
}
