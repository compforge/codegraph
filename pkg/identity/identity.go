// Package identity separates comparable keys from deterministic external IDs.
package identity

// Keyed supplies a comparable key within the scope defined by the object.
// A key can be local to one analysis and need never be encoded.
type Keyed[K comparable] interface {
	Key() K
}

// Identity provides a reproducible ID for a fixed identity. The same object
// may acquire new evidence without changing its ID.
type Identity interface {
	ID() string
}
