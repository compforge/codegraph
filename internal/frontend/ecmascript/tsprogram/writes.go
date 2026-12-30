package tsprogram

import (
	"context"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
)

// One checker owns the symbol identities. Keep the original targets for
// field checks that can cross receiver identities.
type fileWrites struct {
	targets []*ast.Node
	byRoot  map[*ast.Symbol][]*ast.Node
	aliases []*ast.Node
}

func writeRoot(c *checker.Checker, n *ast.Node) *ast.Symbol {
	n = ast.SkipParentheses(n)
	for ast.IsAccessExpression(n) {
		n = ast.SkipParentheses(n.Expression())
	}
	if !ast.IsIdentifier(n) {
		return nil
	}
	return c.GetSymbolAtLocation(n)
}

// constAlias is shared with the exact path comparison. A write can
// reach an earlier symbol only through a chain of these initializers.
func constAlias(s *ast.Symbol, use *ast.Node) *ast.Node {
	d := s.ValueDeclaration()
	if d == nil || !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Initializer() == nil || d.End() >= use.End() {
		return nil
	}
	if init := ast.SkipParentheses(d.Initializer()); ast.IsIdentifier(init) {
		return init
	}
	return nil
}

type writeCandidates struct {
	direct, aliases []*ast.Node
}

func (w writeCandidates) all(yield func(*ast.Node) bool) {
	for _, group := range [][]*ast.Node{w.direct, w.aliases} {
		for _, target := range group {
			if !yield(target) {
				return
			}
		}
	}
}

// +spec=Only writes rooted in the same lexical symbol can affect a read,
// except through a const alias. Leave alias chains, keys and closure order
// to the exact check. A computed key still has a receiver.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func (b flowChecks) writesFor(ctx context.Context, c *checker.Checker, read *ast.Node) (writeCandidates, error) {
	w := b.writes[ast.GetSourceFileOfNode(read)]
	if w == nil || len(w.targets) == 0 {
		return writeCandidates{}, nil
	}
	root := writeRoot(c, read)
	if root == nil {
		return writeCandidates{}, nil
	}
	if w.byRoot == nil {
		byRoot := make(map[*ast.Symbol][]*ast.Node)
		var aliases []*ast.Node
		for _, target := range w.targets {
			if err := ctx.Err(); err != nil {
				return writeCandidates{}, err
			}
			if err := b.charge(); err != nil {
				return writeCandidates{}, err
			}
			s := writeRoot(c, target)
			if s == nil {
				continue
			}
			if constAlias(s, target) != nil {
				aliases = append(aliases, target)
			} else {
				byRoot[s] = append(byRoot[s], target)
			}
		}
		w.byRoot, w.aliases = byRoot, aliases
	}
	return writeCandidates{direct: w.byRoot[root], aliases: w.aliases}, nil
}
