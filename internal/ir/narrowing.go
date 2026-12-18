package ir

// Tests are immutable must-facts. A branch does not solve or cache a
// receiver early, since its type can depend on another narrowed expression.
type Narrowing struct {
	Instance Type
	Tests    []Discriminant
}

func (g *Graph) RecordNarrowing(path string, proofs map[Span]Narrowing) {
	g.Narrowed[path] = proofs
	g.proofs += len(proofs)
}
