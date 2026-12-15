// Evidence precision is part of the public value model.
package pkg

// Confidence describes static evidence precision, not a calibrated probability.
type Confidence string

const (
	// Exact identifies a relation established under the supported static semantics.
	Exact Confidence = "exact"
	// Constrained has lexical, import, receiver or type evidence that narrows the candidates.
	Constrained Confidence = "constrained"
	// Speculative relies on spelling, conventions or partial structural matches.
	Speculative Confidence = "speculative"
)

func (c Confidence) rank() int {
	switch c {
	case Exact:
		return 3
	case Constrained:
		return 2
	case Speculative:
		return 1
	default:
		return 0
	}
}

// Valid reports whether c is one of the three supported evidence tiers.
func (c Confidence) Valid() bool { return c.rank() != 0 }

// AtLeast compares evidence precision; unknown values never satisfy a threshold.
func (c Confidence) AtLeast(other Confidence) bool {
	return c.Valid() && other.Valid() && c.rank() >= other.rank()
}

// Stronger combines independent proofs without promoting repeated weak evidence.
func (c Confidence) Stronger(other Confidence) Confidence {
	if other.rank() > c.rank() {
		return other
	}
	return c
}

// Weaker caps a derivation at its weakest necessary premise.
func (c Confidence) Weaker(other Confidence) Confidence {
	if other.rank() < c.rank() {
		return other
	}
	return c
}
