package project

import (
	"encoding/json"

	gts "github.com/odvcencio/gotreesitter"
)

// TSConfig describes only explicit per-file emit layouts. Inheritance and
// bundling require additional evidence before inferring source locations.
type TSConfig struct {
	CompilerOptions struct {
		RootDir, OutDir, OutFile, JSX string
		NoEmit, EmitDeclarationOnly   bool
	}
	Extends                 json.RawMessage
	Files, Include, Exclude []string
}

func (*TSConfig) Language() string { return "typescript" }

func (x *extraction) tsconfig(root *gts.Node) {
	var cfg TSConfig
	if err := json.Unmarshal(x.f.Source, &cfg); err != nil {
		x.issue(root, "invalid TypeScript config")
		return
	}
	opt := cfg.CompilerOptions
	if opt.NoEmit || opt.EmitDeclarationOnly || opt.OutFile != "" || opt.RootDir == "" || opt.OutDir == "" {
		return
	}
	if len(cfg.Extends) > 0 {
		x.issue(root, "inherited TypeScript output layout is unsupported")
		return
	}
	x.f.ImportConfig = &cfg
}
