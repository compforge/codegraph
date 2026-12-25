package ir

// InterfaceDispatch holds two independent inputs for one compilation unit.
// The adapter proves method correspondence and receiver identity. Only the
// dispatch pass combines them into possible call targets.
// +link=component://docs/analysis.md#接口实参分派
type InterfaceDispatch struct {
	Arguments []InterfaceArgument
	Calls     map[string][]InterfaceCall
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
