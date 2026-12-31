package golang

import (
	"bytes"
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"path"
	"strconv"
	"time"

	"github.com/compforge/codegraph/internal/ir"
)

// Extract uses one Go syntax tree for declarations, lexical binding and calls.
// +spec=The parse budget applies to parsing only. go/parser cannot be interrupted,
// so check both sides of the call and discard late or incomplete trees.
// +link=component://docs/compiler/README.md
func Extract(ctx context.Context, f ir.Facts, timeout time.Duration) (ir.Facts, error) {
	parseCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := parseCtx.Err(); err != nil {
		return f, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, f.Path, f.Source, parser.ParseComments)
	if expired := parseCtx.Err(); expired != nil {
		return f, expired
	}
	if err != nil {
		return f, fmt.Errorf("parse %s: incomplete syntax tree: %w", f.Path, err)
	}
	f.Package = file.Name.Name
	span := Span{Start: fset.Position(file.Package).Offset, End: fset.Position(file.Name.End()).Offset}
	key := ir.NamespaceKey{Language: f.Language, Kind: "Package", Anchor: path.Dir(f.Path), Name: f.Package}
	f.Namespace = key.Declare(f.Package, span, "source_namespace")
	for _, spec := range file.Imports {
		name, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return f, fmt.Errorf("parse %s: invalid import: %w", f.Path, err)
		}
		imp := Import{Form: ir.FormNamespace, Path: name, Binding: path.Base(name), Span: Span{Start: fset.Position(spec.Pos()).Offset, End: fset.Position(spec.End()).Offset}}
		if spec.Name != nil {
			imp.Alias = spec.Name.Name
			switch imp.Alias {
			case ".":
				imp.Form = ir.FormWildcard
			case "_":
				imp.Form = ir.FormSideEffect
			}
		}
		f.Imports = append(f.Imports, imp)
	}
	if bytes.Contains(f.Source, []byte("//go:embed")) {
		f.Issues = append(f.Issues, Issue{Code: "unsupported_resource", Message: "go:embed dependencies are not resolved", Subject: "resources", Span: Span{End: len(f.Source)}})
	}
	extractGo(&f, file, fset)
	return f, ctx.Err()
}
