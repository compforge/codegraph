package analysis

// Goal defines when a request has enough evidence to finish.
// Scope limits where to look, and Roots identify where to start.
// +link=component://docs/analysis.md#选择分析目标
type Goal uint8

const (
	// RootsOnly publishes only the explicitly selected documents.
	RootsOnly Goal = iota
	// AllDocuments covers the entire scope. Optional document roots go first.
	AllDocuments
	// Dependencies follows static imports from the document roots.
	Dependencies
	// Callees finds direct calls from the first root, a declaration.
	Callees
	// Callers finds direct callers of that declaration within the scope.
	Callers
)
