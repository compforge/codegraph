package ir

import "fmt"

type Limits struct{ Entities, Relations, Evidence, TypeSteps, FlowSteps int }
type LimitError struct {
	Resource            string
	Used, Adding, Limit int
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("analysis %s limit: used=%d adding=%d limit=%d", e.Resource, e.Used, e.Adding, e.Limit)
}

func (x *Index) setLimits(limits Limits) {
	x.limits = limits
	x.reserve("Entities", 0, len(x.Nodes), limits.Entities)
	x.reserve("Relations", 0, len(x.Edges), limits.Relations)
	x.reserve("Evidence", 0, x.EvidenceCount, limits.Evidence)
}

func (x *Index) Err() error { return x.err }
func (x *Index) reserve(resource string, used, adding, limit int) bool {
	if x.err != nil {
		return false
	}
	if limit > 0 && adding > limit-used {
		x.err = &LimitError{resource, used, adding, limit}
		return false
	}
	return true
}
func (x *Index) registerNode(e Node) {
	key := e.Key()
	if _, exists := x.Nodes[key]; !exists && !x.reserve("Entities", len(x.Nodes), 1, x.limits.Entities) {
		return
	}
	if x.err == nil {
		x.Nodes[key] = e
	}
}

var ErrEntityLimit = fmt.Errorf("entity limit reached")

func (e *LimitError) Unwrap() error {
	switch e.Resource {
	case "Entities":
		return ErrEntityLimit
	case "Relations":
		return ErrEdgeLimit
	case "Evidence":
		return ErrEvidenceLimit
	}
	return nil
}
