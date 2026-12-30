package analysis

// GoalKind describes the evidence requested from a snapshot.
type GoalKind uint8

const (
	GraphGoal GoalKind = iota
	DependenciesGoal
	CalleesGoal
	CallersGoal
)

// Goal selects one query. Its zero value requests a graph of the roots.
type Goal struct {
	kind   GoalKind
	path   string
	offset int
}

// Dependencies requests a graph including static dependencies of the roots.
func Dependencies() Goal { return Goal{kind: DependenciesGoal} }

// CalleesAt requests direct calls from the declaration containing offset.
func CalleesAt(path string, offset int) Goal {
	return Goal{kind: CalleesGoal, path: path, offset: offset}
}

// CallersAt requests direct callers of the declaration within Scope.
func CallersAt(path string, offset int) Goal {
	return Goal{kind: CallersGoal, path: path, offset: offset}
}

func (g Goal) Kind() GoalKind { return g.kind }

// Path is the snapshot-relative declaration document, empty for graph goals.
func (g Goal) Path() string { return g.path }

// Offset is the zero-based UTF-8 byte offset within the declaration name.
func (g Goal) Offset() int { return g.offset }
