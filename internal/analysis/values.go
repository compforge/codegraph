package analysis

// ValueFlow is detached syntax. Sites identify expressions, declaration names
// and selector tokens within one file. Only the current build may bind them.
type ValueFlow struct {
	Values        map[Span]ValueExpr
	Receivers     map[Span]Span
	Results       map[Span]ValueExpr
	ObjectAliases map[Span]bool
	Static        map[Span]bool
}

// Each supported operation has at most one prerequisite. Unsupported
// expressions have no entry, so a missing type never becomes a name search.
type ValueExpr struct {
	Op              ValueOp
	Input           Span
	Name, Qualifier string
	Arrays          int
}

type ValueOp uint8

const (
	NamedType ValueOp = iota + 1
	ValueName
	AliasValue
	CallResult
	ElementValue
	MemberValue
)
