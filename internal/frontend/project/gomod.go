package project

import (
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func (x *extraction) gomod() error {
	f, err := modfile.ParseLax(x.f.Path, x.f.Source, nil)
	if err != nil {
		return err
	}
	if f.Module == nil {
		x.issue(ir.Span{End: len(x.f.Source)}, "Go module manifest has no module declaration")
		return nil
	}
	start, end := f.Module.Syntax.Span()
	source := string(x.f.Source[start.Byte:end.Byte])
	at := start.Byte + len("module")
	at += len(source[len("module"):]) - len(strings.TrimLeft(source[len("module"):], " \t"))
	x.f.Manifest.Project = true
	x.value("name", ir.Span{Start: at, End: end.Byte}, f.Module.Mod.Path, true)
	return nil
}
