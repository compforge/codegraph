package golang

import (
	"bytes"
	"go/ast"
	"go/token"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/internal/frontend/syntax"
)

func (b goBindings) declare(f *Facts, d Declaration, doc *ast.CommentGroup) {
	d.Comments = comments(doc, b.fset)
	d.Documentation = documentation(f, doc, b.fset)
	f.Declarations = append(f.Declarations, d)
}

func documentation(f *Facts, group *ast.CommentGroup, fset *token.FileSet) []ir.Documentation {
	if group == nil {
		return nil
	}
	// go/ast strips carriage returns from Comment.Text, so Comment.End may
	// precede the original terminator. Bind with the AST, slice the source.
	last := fset.Position(group.List[len(group.List)-1].Pos()).Offset
	tail := f.Source[last:]
	end := len(tail)
	if bytes.HasPrefix(tail, []byte("/*")) {
		if at := bytes.Index(tail, []byte("*/")); at >= 0 {
			end = at + 2
		}
	} else if at := bytes.IndexByte(tail, '\n'); at >= 0 {
		end = at
		if end > 0 && tail[end-1] == '\r' {
			end--
		}
	}
	span := Span{Start: fset.Position(group.Pos()).Offset, End: last + end}
	return []ir.Documentation{{Text: string(f.Source[span.Start:span.End]), Span: span}}
}

func declarationDoc(spec, group *ast.CommentGroup, groupSize int) *ast.CommentGroup {
	if spec == nil && groupSize == 1 {
		return group
	}
	return spec
}

func comments(group *ast.CommentGroup, fset *token.FileSet) []Comment {
	if group == nil {
		return nil
	}
	var out []Comment
	for _, c := range group.List {
		base := fset.Position(c.Pos()).Offset
		out = append(out, syntax.ParseMarkers(c.Text, base)...)
	}
	return out
}
