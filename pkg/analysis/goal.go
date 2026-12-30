package analysis

// Goal selects the evidence needed for a particular query.
type Goal struct {
	incoming bool
	path     string
	offset   int
}

// CalleesAt selects the callable whose declaration name contains the
// zero-based byte offset. Its document is the first root.
func CalleesAt(path string, offset int) *Goal {
	return &Goal{path: path, offset: offset}
}

// CallersAt selects incoming calls to the declaration whose name contains
// the zero-based byte offset. Scope bounds the caller search.
func CallersAt(path string, offset int) *Goal {
	return &Goal{incoming: true, path: path, offset: offset}
}

// Path returns the snapshot-relative document containing the declaration.
func (g Goal) Path() string { return g.path }

// Offset returns the zero-based UTF-8 byte offset within the declaration name.
func (g Goal) Offset() int { return g.offset }

// Incoming selects callers. Otherwise the goal selects callees.
func (g Goal) Incoming() bool { return g.incoming }
