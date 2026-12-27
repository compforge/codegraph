package ir

import (
	"context"
	"slices"
)

// InterfaceDispatch holds two independent inputs for one compilation unit.
// The adapter proves method correspondence and receiver identity. Only the
// dispatch pass combines them into possible call targets.
// +link=component://docs/compiler/analysis.md#接口实参分派
type InterfaceDispatch struct {
	Arguments      []InterfaceArgument
	Calls          map[string][]InterfaceCall
	ByMethod       map[Ref][]InterfaceCandidate
	CandidateCount int
}

// InterfaceCandidate refers to the first injection of a specialization.
// An index stays valid as the argument slice grows.
type InterfaceCandidate struct {
	ArgumentIndex int
	Method        Ref
	TestOnly      bool
}

// +spec=Bound distinct candidates as each complete method set arrives.
// Only binding a call spends evidence.
// +link=component://docs/compiler/analysis.md#接口实参分派
func (d *InterfaceDispatch) AddArgument(ctx context.Context, arg InterfaceArgument, remaining int) error {
	if d.ByMethod == nil {
		d.ByMethod = make(map[Ref][]InterfaceCandidate)
	}
	index := len(d.Arguments)
	d.Arguments = append(d.Arguments, arg)
	for _, pair := range arg.Methods {
		if err := ctx.Err(); err != nil {
			return err
		}
		testOnly := arg.TestOnly || pair.TestOnly
		previous := d.ByMethod[pair.Requirement]
		if slices.ContainsFunc(previous, func(old InterfaceCandidate) bool {
			first := &d.Arguments[old.ArgumentIndex]
			return old.Method == pair.Implementation && old.TestOnly == testOnly &&
				first.ParameterInstance == arg.ParameterInstance &&
				first.OpenParameterType == arg.OpenParameterType &&
				first.ParameterOrigin == arg.ParameterOrigin
		}) {
			continue
		}
		if d.CandidateCount >= remaining {
			return ErrEdgeLimit
		}
		d.ByMethod[pair.Requirement] = append(previous, InterfaceCandidate{index, pair.Implementation, testOnly})
		d.CandidateCount++
	}
	return nil
}

// DispatchTypeID denotes an exact type instance or open type parameter
// within this unit. Zero means unknown. A declaration alone loses type arguments.
type DispatchTypeID uint32

// ParameterOrigin identifies a formal in its declaring function, before
// substitution. Two parameters can have exactly the same open type.
type ParameterOrigin struct {
	Path   string
	Offset int
}

// InterfaceArgument records a checked assignment at one argument slot.
// OpenParameterType and ParameterOrigin identify the source of a specialized formal.
type InterfaceArgument struct {
	ArgumentBinding
	ParameterType, ArgumentType          Ref
	ParameterInstance, OpenParameterType DispatchTypeID
	ParameterOrigin                      ParameterOrigin
	TestOnly                             bool
	Methods                              []MethodImplementation
}

// MethodImplementation pairs declarations from a complete method set.
type MethodImplementation struct {
	Requirement, Implementation Ref
	TestOnly                    bool
}

type InterfaceCall struct {
	CallIndex int // Index in Graph.Calls[path], not the unfiltered syntax ordinal.
	InTest    bool
	Receivers []InterfaceReceiver
}

// InterfaceReceiver describes a selector, including a method value. A test
// view can also observe the equivalent production instance.
type InterfaceReceiver struct {
	Instance, ProductionInstance DispatchTypeID
	ParameterOrigin              ParameterOrigin // Only a stable alias identifies a parameter.
}
