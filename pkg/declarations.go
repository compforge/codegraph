package pkg

// Component supplies snapshot-local inputs. All paths are repository-relative.
// Only admitted documents become graph nodes.
type Component struct {
	Root      string
	Manifests []string
	// Entrypoints lists starting documents in priority order for ComponentRoot.
	// These paths do not mark declarations as runtime entrypoints.
	Entrypoints            []string
	GoModule               string
	TypeScriptLibrary      *TypeScriptLibrary
	TypeScriptDeclarations *TypeScriptDeclarations
	// A custom checker owns its library inputs.
	TypeScriptProvider ReceiverProvider `json:"-"`
}

// TypeScriptLibrary supplies dependency declarations and package manifests
// to the in-memory checker. These files cannot become graph endpoints.
// Files and Roots use paths relative to /node_modules. Paths provides
// TypeScript import mappings relative to /src, the admitted source tree.
type TypeScriptLibrary struct {
	Files map[string]string   `json:"files"`
	Roots []string            `json:"roots"`
	Paths map[string][]string `json:"paths"`
}

// TypeScriptDeclarations describes an optional snapshot-local library.
// It contains no graph endpoints. Root limits visibility to a directory
// (empty or "." for the whole snapshot).
// +link=component://docs/frontend/typescript.md#声明环境
type TypeScriptDeclarations struct {
	Globals map[string]DeclarationBinding            `json:"globals"`
	Modules map[string]map[string]DeclarationBinding `json:"modules"`
	Types   map[string]DeclarationMembers            `json:"types"`
}

// DeclarationBinding separates a type from the value of the same name.
// Empty slots are absent. "?" records presence without a known result.
type DeclarationBinding struct {
	// IndexedResult binds the result's sole type argument to T[K] for
	// a factory called with (object: T, key: K).
	IndexedResult bool `json:"indexedResult,omitempty"`
	// Parameters describes direct calls, independently of the result.
	Parameters []DeclarationParameter `json:"parameters,omitempty"`
	Type       string                 `json:"type,omitempty"`
	Value      string                 `json:"value,omitempty"`
	Namespace  bool                   `json:"namespace,omitempty"`
	Construct  string                 `json:"construct,omitempty"`
	Call       string                 `json:"call,omitempty"`
	Overloads  []DeclarationSignature `json:"overloads,omitempty"`
}

// DeclarationParameter describes a fixed contextual input shared by all
// overloads. A "?" preserves the position of an unknown input.
type DeclarationParameter struct {
	// ReceiverArgument uses the selected member signature of the receiver.
	ReceiverArgument bool   `json:"receiverArgument,omitempty"`
	Type             string `json:"type"`
	Nullable         bool   `json:"nullable,omitempty"`
}

// DeclarationSignature records a result and partial input constraints.
// The default adapter can project supported signatures into a virtual
// declaration. The TypeScript checker selects the signature. Another
// matching signature prevents using the result for member resolution.
// Supply declaration files when the original parameter types matter.
// Max is inclusive, or -1 for a rest parameter.
// TypeParameter is one-based. Identity permits inference from a sole
// parameter of the same type when the caller supplies no explicit type.
type DeclarationSignature struct {
	Min           int                 `json:"min"`
	Max           int                 `json:"max"`
	Result        string              `json:"result"`
	TypeParameter int                 `json:"typeParameter,omitempty"`
	Identity      bool                `json:"identity,omitempty"`
	Options       []DeclarationOption `json:"options,omitempty"`
}

// DeclarationOption restricts a property of a direct object argument.
// Argument is zero-based. Kind is "string" or "boolean".
type DeclarationOption struct {
	Argument int    `json:"argument"`
	Property string `json:"property"`
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	Required bool   `json:"required"`
}

// DeclarationMembers maps properties and method results to type
// IDs, string, number, boolean or ?. Map<K,V>, Set<V> and their readonly
// forms take primitive types or IDs. One array or Promise layer is supported.
// Nullable<T> applies to the whole value, e.g. Nullable<string[]>.
// Method results may also use "this" to retain the actual receiver.
type DeclarationMembers struct {
	// ReceiverResults supplies the unknown part of a property or method
	// result from a type argument of the selected receiver.
	ReceiverResults map[string]DeclarationProjection `json:"receiverResults,omitempty"`
	// Variants names every constituent of an object union. Ordinary reads
	// use the common members until a predicate selects a narrower type.
	Variants []string `json:"variants,omitempty"`
	// Literals holds singleton values of required string and boolean properties.
	Literals map[string]string `json:"literals,omitempty"`
	// Parameters covers methods and optional function properties. An empty
	// list on an optional property identifies a zero-argument callback.
	Parameters map[string][]DeclarationParameter `json:"parameters,omitempty"`
	Overloads  map[string][]DeclarationSignature `json:"overloads,omitempty"`
	Properties map[string]string                 `json:"properties"`
	// OptionalProperties gives the type when present. A read can also yield undefined.
	OptionalProperties map[string]string `json:"optionalProperties,omitempty"`
	Methods            map[string]string `json:"methods"`
}

// DeclarationProjection selects a one-based receiver type parameter.
// Nullable applies to the entire result, including any container layer.
type DeclarationProjection struct {
	TypeParameter int  `json:"typeParameter"`
	Nullable      bool `json:"nullable,omitempty"`
}
