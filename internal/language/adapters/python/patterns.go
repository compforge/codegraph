package python

import (
	"errors"
	"strings"

	"github.com/tamnd/gopy/ast"
	"github.com/tamnd/gopy/parser"
	"github.com/tamnd/gopy/parser/lexer"
	"github.com/tamnd/gopy/parser/pegen"
)

// +tmp:text=`Gopy v0.12.3 patternSeqOf drops typed sequences and patternOf takes only the first alternative. Restore successful memoized productions before symtable.Build.`,until=`ParseString preserves MatchMapping.Patterns and MatchClass.KwdAttrs/KwdPatterns and grouped alternatives`
// +case=component://tests/semantics/python_sdk_flow_test.go
func parseModule(source, path string) (*ast.Module, error) {
	if !strings.Contains(source, "match") {
		mod, err := parser.ParseString(source, path, parser.ModeFile)
		if err != nil {
			return nil, err
		}
		return mod.(*ast.Module), nil
	}
	stream := lexer.FromString(source, lexer.ModeFile)
	stream.SetFilename(path)
	p := pegen.New(stream, pegen.StartFile, 0)
	node, err := pegen.Dispatch(p, pegen.StartFile)
	// Keep the error precedence of parser.runParse on this path.
	if errors.Is(err, pegen.ErrParserNotImplemented) {
		if pinned := p.PinnedError(); pinned != nil {
			return nil, pinned
		}
		return nil, parser.ErrParserNotImplemented
	}
	if err != nil {
		return nil, err
	}
	mod, ok := node.(*ast.Module)
	if !ok {
		return nil, parser.ErrParserNotImplemented
	}
	restorePatterns(p)
	return mod, nil
}

// IsMemoized advances the cursor to the end of a successful production.
func memoAt(p *pegen.Parser, i, rule int) any {
	p.Reset(i)
	v, _ := p.IsMemoized(rule)
	return v
}

// Gopy's case_block consumes a single soft keyword before the pattern.
// Only replace the first operand when the SDK kept that exact node.
func restoreAlternatives(p *pegen.Parser, i int) {
	seq, _ := memoAt(p, i, pegen.Rule_or_pattern).([]any)
	if len(seq) == 0 {
		return
	}
	var dst *ast.Pattern
	if as, ok := memoAt(p, i, pegen.Rule_as_pattern).(*ast.MatchAs); ok {
		dst = &as.Pattern
	} else if i > 0 {
		if arm, ok := memoAt(p, i-1, pegen.Rule_case_block).(*ast.MatchCase); ok {
			dst = &arm.Pattern
		}
	}
	if dst != nil {
		if group, ok := gatheredPattern(seq).(*ast.MatchOr); ok && *dst == group.Patterns[0] {
			*dst = group
		}
	}
}

// A nested mapping or class owns its own pairs. Pair contents and bounds
// both come from successful SDK productions, without scanning source text.
func restorePatterns(p *pegen.Parser) {
	type group struct {
		end      int
		pattern  ast.Pattern
		complete bool
		key      int
	}
	var stack []group
	for i, end := 0, p.Mark(); i < end; i++ {
		for len(stack) > 0 && stack[len(stack)-1].end <= i {
			stack = stack[:len(stack)-1]
		}
		restoreAlternatives(p, i)
		switch n := memoAt(p, i, pegen.Rule_closed_pattern).(type) {
		case *ast.MatchMapping:
			stack = append(stack, group{end: p.Mark(), pattern: n, complete: len(n.Patterns) != 0})
		case *ast.MatchClass:
			stack = append(stack, group{end: p.Mark(), pattern: n, complete: len(n.KwdPatterns) != 0 || len(n.KwdAttrs) != 0})
		}
		if len(stack) == 0 || stack[len(stack)-1].complete {
			continue
		}
		current := &stack[len(stack)-1]
		parent := current.pattern
		rule := pegen.Rule_key_value_pattern
		if _, ok := parent.(*ast.MatchClass); ok {
			rule = pegen.Rule_keyword_pattern
		}
		pair, ok := memoAt(p, i, rule).([2]any)
		if !ok {
			continue
		}
		child := gatheredPattern(pair[1])
		switch n := parent.(type) {
		case *ast.MatchMapping:
			if current.key < len(n.Keys) && pair[0] == n.Keys[current.key] {
				current.key++
				if child != nil {
					n.Patterns = append(n.Patterns, child)
				}
			}
		case *ast.MatchClass:
			if attr, ok := pair[0].(*ast.Name); ok && child != nil {
				n.KwdAttrs = append(n.KwdAttrs, attr.Id)
				n.KwdPatterns = append(n.KwdPatterns, child)
			}
		}
	}
}

// Parentheses nest gather sequences. OR is associative, so flatten
// only those wrappers, keeping the original SDK nodes in source order.
// In particular the first node must still be Gopy's patternOf result.
func appendAlternatives(out ast.Seq[ast.Pattern], value any) ast.Seq[ast.Pattern] {
	switch item := value.(type) {
	case ast.Pattern:
		return append(out, item)
	case []any:
		for _, alt := range item {
			out = appendAlternatives(out, alt)
		}
	}
	return out
}

func gatheredPattern(value any) ast.Pattern {
	patterns := appendAlternatives(nil, value)
	switch len(patterns) {
	case 0:
		return nil
	case 1:
		return patterns[0]
	}
	span := patterns[0].Position()
	end := patterns[len(patterns)-1].Position()
	span.EndLineno, span.EndColOffset = end.EndLineno, end.EndColOffset
	return &ast.MatchOr{Patterns: patterns, Pos: span}
}
