package ir

// FunctionSummary describes value-producing exits for one callable. Inference
// solves their joint type at ResultKey, independently of the callable value.
type FunctionSummary struct {
	Returns []Span
	// A declared result owns type inference but does not hide the returned value.
	DeclaredResult bool
	// MayOmitValue includes reachable fallthrough, bare and nullish returns.
	MayOmitValue bool
	Async        bool
}

// ReturnCoverage describes the reachable value exits, independently
// of whether their types or runtime targets have been resolved.
type ReturnCoverage uint8

const (
	UnknownReturns ReturnCoverage = iota
	NoValueReturns
	PartialReturns
	CompleteReturns
)

func (s *FunctionSummary) Coverage() ReturnCoverage {
	switch {
	case s == nil:
		return UnknownReturns
	case len(s.Returns) == 0:
		return NoValueReturns
	case s.MayOmitValue:
		return PartialReturns
	default:
		return CompleteReturns
	}
}

// SynchronousReturns supplies a value only if every normal exit does.
// An async body describes a wrapped result, never a direct callable.
// +link=component://docs/compiler/analysis.md#函数摘要
func (s *FunctionSummary) SynchronousReturns() []Span {
	if s.Coverage() != CompleteReturns || s.Async {
		return nil
	}
	return s.Returns
}

// RecordFunctionSummaries transfers the results in StructuredFlow order.
// +spec=Commit summaries only after the document's flow analysis succeeds.
// Inline arguments without a declaration expire with frontend preparation.
// +link=component://docs/ir/README.md#函数返回摘要
func (g *Graph) RecordFunctionSummaries(path string, summaries []*FunctionSummary) {
	program := g.Scope.Files[path].StructuredFlow
	for i, s := range summaries {
		if s == nil {
			continue
		}
		body := program[i]
		if body.ResultOwner < 0 {
			if g.Preparation.InlineSummaries == nil {
				g.Preparation.InlineSummaries = make(map[SourceLocation]*FunctionSummary)
			}
			g.Preparation.InlineSummaries[SourceLocation{Path: path, Span: body.ResultSite}] = s
			continue
		}
		ref := DeclarationRef(path, body.ResultOwner)
		n, ok := g.Index.Nodes[ref]
		if !ok {
			continue
		}
		n.Summary = s
		g.Index.Nodes[ref] = n
	}
}
