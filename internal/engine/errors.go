package engine

import (
	"errors"

	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg"
)

var (
	// ErrSnapshotChanged indicates different content for an already admitted path.
	ErrSnapshotChanged = errors.New("source changed within graph snapshot")
	// ErrDocumentNotFound indicates that the requested document is absent.
	ErrDocumentNotFound = errors.New("document not found in graph")
	// ErrBuildBudget indicates an exhausted build limit. Use errors.Is to test it.
	ErrBuildBudget = pkg.ErrBuildBudget
	// ErrQueryBudget indicates an exhausted query limit.
	ErrQueryBudget = graphstore.ErrBudget
	// ErrUnsupportedQuery indicates a plan outside the supported read-only subset.
	ErrUnsupportedQuery = graphstore.ErrUnsupportedQuery
	// ErrReadOnly indicates a query that attempts a disallowed operation.
	ErrReadOnly = graphstore.ErrReadOnly
)

// BuildBudgetError describes work rejected by an analysis, selection or publication limit.
type BuildBudgetError = pkg.BuildBudgetError
