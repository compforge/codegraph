package python

import (
	"bytes"
	"sort"

	"github.com/tamnd/gopy/ast"
	"github.com/tamnd/gopy/parser/lexer"
	"github.com/tamnd/gopy/token"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Gopy counts bytes in its normalized buffer. All published spans
// must index the original document, including a BOM and CRLF pairs.
// +link=component://docs/frontend.md#语法事实与语言规则
type sourcePositions struct {
	bom          int
	crlf         []int
	lines        []int
	tokenEnds    []int
	names        []Span
	stringsByEnd map[int]Span
	markers      map[int][]ir.Comment
	decorators   map[int]int
}

func (s *sourcePositions) original(offset int) int {
	return s.bom + offset + sort.SearchInts(s.crlf, offset)
}

func (d *Dialect) tokens() {
	src := d.f.Source
	if bytes.HasPrefix(src, []byte("\xef\xbb\xbf")) {
		d.bom = 3
	}
	for i := d.bom; i+1 < len(src); i++ {
		if src[i] == '\r' && src[i+1] == '\n' {
			d.crlf = append(d.crlf, i-d.bom-len(d.crlf))
		}
	}
	d.stringsByEnd = map[int]Span{}
	d.markers = map[int][]ir.Comment{}
	d.decorators = map[int]int{}
	var literal Span
	it := lexer.FromString(string(src), lexer.ModeFile)
	it.SetExtraTokens(true)
	for {
		t := it.Get()
		// Adjacent string tokens form one literal, even across a continued line.
		if t.Kind != token.STRING && t.Kind != token.NL && t.Kind != token.COMMENT {
			literal = Span{}
		}
		switch t.Kind {
		case token.ENDMARKER, token.ERRORTOKEN:
			return
		case token.INDENT, token.DEDENT, token.ENCODING:
			continue
		}
		if t.End.Line <= 0 || t.End.Col < 0 || t.StartOffset < 0 || t.EndOffset < t.StartOffset {
			continue
		}
		// An escaped newline in a string may not advance the SDK's line
		// number. Anchor each logical line to the lexer's byte offset.
		for len(d.lines) < t.End.Line {
			d.lines = append(d.lines, 0)
		}
		start := t.EndOffset - t.End.Col
		d.lines[t.End.Line-1] = start
		// +why=A single-line suite can end at column zero of the next
		// line. On an empty line only the newline supplies that offset.
		if t.Kind == token.NEWLINE || t.Kind == token.NL {
			continue
		}
		at := Span{Start: d.original(t.StartOffset), End: d.original(t.EndOffset)}
		if at.End > len(src) {
			continue
		}
		// Gopy emits punctuation as OP before the parser classifies it.
		if t.Kind == token.OP && string(t.Bytes) == ";" {
			continue
		}
		decorator := t.Kind == token.OP && string(t.Bytes) == "@"
		if decorator || t.Kind == token.COMMENT {
			if from := d.original(start); from >= 0 && from <= at.Start && len(bytes.TrimSpace(src[from:at.Start])) == 0 {
				if decorator {
					d.decorators[t.End.Line] = at.Start
				} else {
					d.markers[t.End.Line] = syntax.ParseMarkers(d.text(at), at.Start)
				}
			}
			if t.Kind == token.COMMENT {
				continue
			}
		}
		if t.Kind == token.NAME {
			d.names = append(d.names, at)
		}
		if t.Kind == token.STRING {
			if literal.End == 0 {
				literal.Start = at.Start
			}
			literal.End = at.End
			d.stringsByEnd[at.End] = literal
		}
		// Only the last code token on each line can end a suite.
		if n := len(d.tokenEnds); n > 0 && d.tokenEnds[n-1] > d.original(start) {
			d.tokenEnds[n-1] = at.End
		} else {
			d.tokenEnds = append(d.tokenEnds, at.End)
		}
	}
}

// +why=Pattern captures and exception aliases carry a spelling, but Gopy
// positions cover the entire construct. Never match a substring or a string literal.
func (d *Dialect) token(s Span, name string) Span {
	i := sort.Search(len(d.names), func(i int) bool { return d.names[i].Start >= s.Start })
	for _, at := range d.names[i:] {
		if at.End > s.End {
			break
		}
		if d.text(at) == name {
			return at
		}
	}
	return Span{}
}

func (d *Dialect) span(p ast.Pos) Span {
	if p.Lineno <= 0 || p.Lineno > len(d.lines) || p.EndLineno < p.Lineno {
		return Span{}
	}
	a := d.original(d.lines[p.Lineno-1] + p.ColOffset)
	b := len(d.f.Source)
	if p.EndLineno <= len(d.lines) {
		b = d.original(d.lines[p.EndLineno-1] + p.EndColOffset)
	} else if p.EndColOffset != 0 {
		return Span{}
	}
	if a < 0 || b < a || b > len(d.f.Source) {
		return Span{}
	}
	return Span{Start: a, End: b}
}

// Gopy may end a suite at NEWLINE or the following DEDENT. Trailing
// whitespace and comments belong to neither declaration.
func (d *Dialect) suiteEnd(span Span) int {
	i := sort.SearchInts(d.tokenEnds, span.End+1)
	if i > 0 && d.tokenEnds[i-1] > span.Start {
		return d.tokenEnds[i-1]
	}
	return span.End
}

func (d *Dialect) decoratorSpan(e ast.Expr) Span {
	at := d.span(e.Position())
	if prefix, ok := d.decorators[e.Position().Lineno]; ok && prefix < at.Start {
		at.Start = prefix
	}
	return at
}

func (d *Dialect) literal(at Span) Span {
	if s, ok := d.stringsByEnd[at.End]; ok {
		return s
	}
	return at
}

// +tmp:text=`Gopy v0.12.3 can propagate a string's line-one start into an attribute and its call.`,until=`Gopy preserves string receiver start lines`
// +link=component://docs/frontend.md#语法事实与语言规则
func (d *Dialect) memberReceiver(node ast.Expr, enclosing *Span) Span {
	at := d.span(node.Position())
	if _, ok := node.(*ast.Constant); !ok {
		return at
	}
	receiver := d.literal(at)
	// Parentheses can give the enclosing expression its own start.
	if enclosing.Start == at.Start {
		enclosing.Start = receiver.Start
	}
	return receiver
}
