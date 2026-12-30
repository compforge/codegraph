package graph

import "iter"

type GapKind string

// Gap identifies missing evidence and the first level that requires it.
type Gap struct {
	Kind     GapKind
	Required Level
}

// GapContext bounds the evaluation by the analysis actually performed.
type GapContext struct {
	Through Level
}

// Element describes a semantic rule. A nil sequence means that this kind
// has no rule yet. A non-nil empty sequence means all checks passed.
type Element interface {
	Gaps(GapContext) iter.Seq[Gap]
}

// ElementState holds derived progress. It never contributes to identity.
type ElementState struct {
	Level Level
}

type Node[K comparable] struct {
	ElementState
	Ref K
}

func (n Node[K]) Key() K { return n.Ref }

type Edge[K comparable] struct {
	ElementState
	Source, Target K
}

func (e Edge[K]) SourceKey() K { return e.Source }
func (e Edge[K]) TargetKey() K { return e.Target }

// EvaluateLevel returns the highest completed prefix of the checked levels.
// +spec=The earliest unmet requirement wins regardless of iteration order.
// +link=component://docs/ir/README.md#语义完整性
func EvaluateLevel(e Element, ctx GapContext) Level {
	level := ctx.Through
	if level == Unknown || level.Validate() != nil {
		return Unknown
	}
	gaps := e.Gaps(ctx)
	if gaps == nil {
		return Unknown
	}
	for gap := range gaps {
		switch gap.Required {
		case O2:
			if level == O2 {
				level = O1
			}
		case O1:
			level = O0
		default:
			return Unknown
		}
	}
	return level
}
