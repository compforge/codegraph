package fixpoint

import "slices"

// Inputs records distinct dependencies in first-read order. Most expressions
// have few operands. Wide array literals need indexed membership to avoid
// rescanning every preceding element on every solver visit.
// +link=component://docs/compiler/analysis.md#数组元素类型
type Inputs[T comparable] struct {
	ordered []T
	seen    map[T]struct{}
}

func (s *Inputs[T]) Add(key T) bool {
	const small = 16
	if s.seen != nil {
		if _, ok := s.seen[key]; ok {
			return false
		}
	} else {
		if slices.Contains(s.ordered, key) {
			return false
		}
		if len(s.ordered) == small {
			s.seen = make(map[T]struct{}, 2*small)
			for _, k := range s.ordered {
				s.seen[k] = struct{}{}
			}
		}
	}
	if s.seen != nil {
		s.seen[key] = struct{}{}
	}
	s.ordered = append(s.ordered, key)
	return true
}

// Values shares the ordered inputs with the consumer after convergence.
func (s *Inputs[T]) Values() []T { return s.ordered }
