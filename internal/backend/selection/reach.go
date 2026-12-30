package selection

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

type bridgeRole uint8

const (
	excluded bridgeRole = iota
	anchor
	candidate
)

type bridgeNode struct {
	role bridgeRole
	id   int
}

// Labels are one-based anchor numbers. Two distinct labels suffice to
// establish that a path connects different anchors, even in a cycle.
type labels [2]int

func (l *labels) add(label int) bool {
	if l[0] == label || l[1] != 0 {
		return false
	}
	if l[0] == 0 {
		l[0] = label
	} else {
		l[1] = label
	}
	return true
}

func (l labels) connects(other labels) bool {
	return l[0] != 0 && other[0] != 0 && (l[0] != other[0] || l[1] != 0 || other[1] != 0)
}

// +spec=Each candidate propagates at most twice per direction. Each visit
// still charges every incident edge, including repeated source sites.
// +link=component://docs/admission.md#dependency-bridge-规则
func (s *entitySelector) reach(ctx context.Context, g *ir.Adjacency, anchors, candidates int, reverse bool) ([]labels, error) {
	type step struct{ node, label int }
	seen := make([]labels, candidates)
	var queue []step
	walk := func(node, label int) error {
		visit := func(next int) error {
			if err := s.step(ctx); err != nil {
				return err
			}
			if next >= anchors && seen[next-anchors].add(label) {
				queue = append(queue, step{next, label})
			}
			return nil
		}
		// Keep each range bound to a concrete iterator. Choosing an iterator
		// through a variable makes the per-node yield closure escape.
		if reverse {
			for edge := range g.Incoming(node) {
				if err := visit(edge.From); err != nil {
					return err
				}
			}
		} else {
			for edge := range g.Outgoing(node) {
				if err := visit(edge.To); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for node := range anchors {
		if err := walk(node, node+1); err != nil {
			return nil, err
		}
	}
	for i := 0; i < len(queue); i++ {
		if err := s.step(ctx); err != nil {
			return nil, err
		}
		if err := walk(queue[i].node, queue[i].label); err != nil {
			return nil, err
		}
	}
	return seen, nil
}
