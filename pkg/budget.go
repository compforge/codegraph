package pkg

import (
	"errors"
	"fmt"
)

// ErrBuildBudget identifies an exhausted build limit.
var ErrBuildBudget = errors.New("build budget exceeded")

// BuildBudgetError describes work rejected by an analysis, selection or publication limit.
// It matches ErrBuildBudget via errors.Is; errors.As exposes the budget details.
// Material admission and extraction may wrap ErrBuildBudget without these details.
// +spec=Structured build budget errors preserve the ErrBuildBudget category through wrapping.
type BuildBudgetError struct {
	// Stage identifies the phase, such as analysis, selection, source-use or directory.
	Stage string
	// Resource names the exhausted limit, such as Evidence, SelectionSteps or MaxNodes.
	Resource string
	// Used is the quantity before the rejected addition; Adding is its size.
	Used, Adding int
	// Limit is the configured maximum for Resource.
	Limit int
}

func (e *BuildBudgetError) Error() string {
	return fmt.Sprintf("%s: %s %s (used=%d, adding=%d, limit=%d)", ErrBuildBudget, e.Stage, e.Resource, e.Used, e.Adding, e.Limit)
}

func (e *BuildBudgetError) Is(target error) bool {
	return target == ErrBuildBudget
}
