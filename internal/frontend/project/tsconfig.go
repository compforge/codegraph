package project

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/buke/typescript-go-internal/v7/pkg/collections"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/diagnostics"
	"github.com/buke/typescript-go-internal/v7/pkg/tsoptions"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"
	"github.com/buke/typescript-go-internal/v7/pkg/vfs/vfstest"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// TSConfig contains only the detached per-file emit layout. RootDir,
// OutDir and Files are snapshot-relative. Globs are relative to the config.
type TSConfig struct {
	RootDir, OutDir         string
	PreserveJSX             bool
	Files, Include, Exclude []string
}

func (*TSConfig) Language() string { return "typescript" }

// +spec=The compiler sees a single configuration document. Missing project
// files are expected in Partial Compilation. No host files are discoverable.
// +link=component://docs/frontend/README.md
func ExtractTSConfig(ctx context.Context, f ir.Facts, timeout time.Duration) (ir.Facts, error) {
	parseCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := parseCtx.Err(); err != nil {
		return f, err
	}
	name := path.Join("/src", f.Path)
	host := tsoptions.NewDefaultParseConfigHost(vfstest.FromMap(map[string]string{name: string(f.Source)}, tspath.CaseSensitive))
	config, problems := tsoptions.GetParsedCommandLineOfConfigFile(tspath.RootedFilePath(name), nil, nil, host, nil)
	if err := parseCtx.Err(); err != nil {
		return f, err
	}
	if len(problems) != 0 || config == nil || len(config.ConfigFile.SourceFile.Diagnostics()) > 0 {
		return f, fmt.Errorf("parse %s: invalid TypeScript config", f.Path)
	}
	opt := config.CompilerOptions()
	if opt.NoEmit.IsTrue() || opt.EmitDeclarationOnly.IsTrue() || opt.OutFile != "" || opt.RootDir == "" || opt.OutDir == "" {
		return f, nil
	}
	raw, ok := config.Raw.(*collections.OrderedMap[string, any])
	if !ok {
		return f, nil
	}
	issue := func(message string) (ir.Facts, error) {
		f.Issues = append(f.Issues, ir.Issue{Code: "unsupported_manifest", Subject: "document", Message: message, Span: ir.Span{End: len(f.Source)}})
		return f, nil
	}
	if raw.Has("extends") {
		return issue("inherited TypeScript output layout is unsupported")
	}
	for _, d := range config.Errors {
		if d.Code() != diagnostics.No_inputs_were_found_in_config_file_0_Specified_include_paths_were_1_and_exclude_paths_were_2.Code() {
			return issue(fmt.Sprintf("invalid TypeScript output configuration (TS%d)", d.Code()))
		}
	}
	options, _ := raw.GetOrZero("compilerOptions").(*collections.OrderedMap[string, any])
	if options == nil {
		return f, nil
	}
	for _, key := range []string{"rootDir", "outDir"} {
		dir, _ := options.GetOrZero(key).(string)
		// Check before normalization can fold a path outside the snapshot back into /src.
		dir = tspath.NormalizeSlashes(dir)
		if dir == "" || tspath.IsRootedDiskPath(dir) || !fs.ValidPath(path.Join(path.Dir(f.Path), dir)) {
			return f, nil
		}
	}
	root, ok := snapshotDir(opt.RootDir)
	out, valid := snapshotDir(opt.OutDir)
	if !ok || !valid {
		return f, nil
	}
	cfg := &TSConfig{RootDir: root, OutDir: out, PreserveJSX: opt.Jsx == core.JsxEmitPreserve}
	for _, file := range config.LiteralFileNames() {
		if src, inside := strings.CutPrefix(file.AsString(), "/src/"); inside {
			cfg.Files = append(cfg.Files, src)
		}
	}
	cfg.Include = configPatterns(raw.GetOrZero("include"))
	cfg.Exclude = configPatterns(raw.GetOrZero("exclude"))
	if !raw.Has("include") && !raw.Has("files") {
		cfg.Include = []string{"**/*"}
	}
	if !raw.Has("exclude") {
		cfg.Exclude = []string{opt.OutDir.AsString()}
	}
	f.ImportConfig = cfg
	return f, ctx.Err()
}

func snapshotDir(name tspath.RootedDirectoryPath) (string, bool) {
	if name == "/src" {
		return ".", true
	}
	return strings.CutPrefix(name.AsString(), "/src/")
}

func configPatterns(value any) []string {
	values, _ := value.([]any)
	var patterns []string
	for _, v := range values {
		if s, ok := v.(string); ok {
			patterns = append(patterns, s)
		}
	}
	return patterns
}
