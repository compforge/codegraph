package ir

import "fmt"

// CallInputs belongs to the call resolution phase. Only detached operands
// and the operations that consume them cross the checkpoint.
type CallInputs struct {
	Plans   []CallPlan
	Checked CheckedCallInputs
	Modules ModuleCallInputs
}

func (in *CallInputs) Release() {
	*in = CallInputs{}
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
// +link=component://docs/compiler/pipeline.md#编译顺序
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

// VerifyPlans checks the same ordered partition on fresh and replayed inputs.
func (in *CallInputs) VerifyPlans(files map[string]Facts) error {
	seen := make(map[string]bool, len(files))
	for i, p := range in.Plans {
		if len(p.Paths) == 0 || !p.Valid() || i > 0 && in.Plans[i-1].Name >= p.Name {
			return fmt.Errorf("invalid call plan %q", p.Name)
		}
		for j, path := range p.Paths {
			if _, ok := files[path]; !ok || seen[path] || j > 0 && p.Paths[j-1] >= path {
				return fmt.Errorf("invalid document %q in call plan %q", path, p.Name)
			}
			seen[path] = true
		}
	}
	if len(seen) != len(files) {
		return fmt.Errorf("incomplete call plans")
	}
	return nil
}
