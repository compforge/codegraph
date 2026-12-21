package syntax

import (
	"github.com/compforge/codegraph/internal/ir"
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"
)

type ModuleDialect interface {
	Enrich(*Facts, *gts.Tree, canopy.FactSet)
	CollectScopes(*Facts, *gts.Tree, canopy.FactSet, *ir.ScopeFacts)
	AnalyzeScopes(*ir.ScopeFacts) *ir.SymbolTable
	Parameters(*gts.Node, *gts.Language, []canopy.SignatureFact) (names []*gts.Node, expressions []ParameterExpression, handled bool)
	Self(*Facts, *gts.Tree, int, string, []canopy.SignatureFact) bool
	// UnownedBodies excludes deferred calls without a declaration to own them.
	UnownedBodies() []Span
}
type ModuleExtractor struct {
	Dialect         ModuleDialect
	AdditionalFacts canopy.FactKind
	lexical         *ir.SymbolTable
	signatures      []canopy.SignatureFact
}

func NodeContains(outer, inner *gts.Node) bool {
	return outer != nil && inner != nil && outer.StartByte() <= inner.StartByte() && outer.EndByte() >= inner.EndByte()
}

// ParameterExpression retains downward ancestry even for grammars with hidden parents.
type ParameterExpression struct{ Node, Parameter *gts.Node }
