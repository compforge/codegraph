package semantics_test

import (
	"context"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=A custom provider's source location does not include the SDK's
// proof of the exact annotation path, even if it names the same property.
func TestTSPropertyProviderConfidence(t *testing.T) {
	const model = "export interface Row {label:string}"
	const src = "import {Row} from '../model'; export function read(x:Row){ return x.label }"
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		for _, custom := range []bool{false, true} {
			opts := cg.Options{Level: level}
			want := cg.Exact
			if custom {
				want = cg.Constrained
				opts.Components = []cg.Component{{Root: "."}}
				opts.Components[0].TypeScriptProvider = func(_ context.Context, _ pkg.ReceiverProject, sites []pkg.MemberSite) (map[pkg.MemberSite]pkg.ReceiverType, error) {
					out := map[pkg.MemberSite]pkg.ReceiverType{}
					at := strings.Index(model, "label")
					for _, s := range sites {
						if s.Name == "label" {
							out[s] = pkg.ReceiverType{Member: pkg.Location{Path: "model.ts", StartByte: at, EndByte: at + 5}}
						}
					}
					return out, nil
				}
			}
			g, _, err := cg.Analyze(t.Context(), "confidence", []cg.Document{{Path: "app/use.ts", Content: []byte(src)}, {Path: "model.ts", Content: []byte(model)}}, opts)
			if err != nil {
				t.Fatal(err)
			}
			target := g.Find("model.ts", cg.Property, "Row.label")[0]
			reads := g.RelationsTo(target.ID, cg.Reads)
			if len(reads) != 1 || reads[0].Confidence != want || reads[0].Location.StartByte != strings.Index(src, "label") {
				t.Fatalf("%v custom=%v: %v", level, custom, reads)
			}
			checkDependencyEvidence(t, g, reads[0].ID)
		}
	}
}
