package ir

// DispatchTypeID denotes an exact type instance or open type parameter
// within this unit. Zero means unknown. A declaration alone loses type arguments.
type DispatchTypeID uint32

// ParameterOrigin identifies a formal in its declaring function, before
// substitution. Two parameters can have exactly the same open type.
type ParameterOrigin struct {
	Path   string
	Offset int
}

// MethodImplementation pairs declarations from a complete method set.
type MethodImplementation struct {
	Requirement, Implementation Ref
	TestOnly                    bool
}

// InterfaceReceiver describes a selector, including a method value. A test
// view can also observe the equivalent production instance.
type InterfaceReceiver struct {
	Instance, ProductionInstance DispatchTypeID
	ParameterOrigin              ParameterOrigin // Only a stable alias identifies a parameter.
}
