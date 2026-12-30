package codegraph

import "github.com/compforge/codegraph/internal/engine"

var (
	// ErrSnapshotChanged indicates different content for an already admitted path.
	ErrSnapshotChanged = engine.ErrSnapshotChanged
	// ErrDocumentNotFound indicates that the requested document is absent.
	ErrDocumentNotFound = engine.ErrDocumentNotFound
	// ErrBuildBudget indicates an exhausted build limit. Use errors.Is to test it.
	ErrBuildBudget = engine.ErrBuildBudget
	// ErrQueryBudget indicates an exhausted query limit.
	ErrQueryBudget = engine.ErrQueryBudget
	// ErrReadOnly indicates a query that attempts a disallowed operation.
	ErrReadOnly = engine.ErrReadOnly
)

// BuildBudgetError describes work rejected by an analysis, selection or publication limit.
type BuildBudgetError = engine.BuildBudgetError
