package analysis

import "github.com/compforge/codegraph/pkg/graph"

// Level selects the depth of analysis. Requests without a level inherit the session default.
type Level = graph.Level

const (
	O0 = graph.O0
	O1 = graph.O1
	O2 = graph.O2
)
