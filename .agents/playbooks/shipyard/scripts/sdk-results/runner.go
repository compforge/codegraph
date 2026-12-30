package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

type fixture struct {
	group, id string
	docs      []cg.Document
	expected  []string
	check     func(fixture, *cg.Graph) sample
}

func document(path, source string) cg.Document {
	return cg.Document{Path: path, Content: []byte(source)}
}

// Use the candidate's fixtures with the module from the working directory.
func run(before report, compare bool, language string) (report, bool) {
	current := report{map[string]*total{}, map[string]sample{}}
	regressed := false
	var suites []func() []fixture
	if language == "go" || language == "all" {
		suites = append(suites, ordinary, nested, merged, methods, callbacks, genericDispatch, callValidity)
	}
	if language == "typescript" || language == "all" {
		suites = append(suites, typeScriptContracts, typeScriptCallables, typeScriptMembers)
	}
	if len(suites) == 0 {
		fail("unknown language " + language)
	}
	for _, suite := range suites {
		for _, f := range suite() {
			data, err := json.Marshal([]any{f.docs, f.expected})
			if err != nil {
				fail(err)
			}
			input := fmt.Sprintf("%x", sha256.Sum256(data))
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				group := f.group + "/" + string(level)
				key := group + "/" + f.id
				if _, exists := current.Results[key]; exists {
					fail("duplicate case " + key)
				}
				old := before.Results[key]
				if compare && old.Input != input {
					fail("incompatible baseline case " + key)
				}
				graph, build, err := cg.Analyze(context.Background(), "probe", f.docs, cg.Options{Level: level, ModulePath: "example.org", Admission: cg.AnalysisAdmission()})
				if err != nil {
					fail(fmt.Errorf("%s: %w", key, err))
				}
				s := f.check(f, graph)
				s.Input = input
				if len(build.Diagnostics) > 0 {
					s.Diagnostics = map[string]int{}
					for _, d := range build.Diagnostics {
						s.Diagnostics[d.Code]++
					}
				}
				if compare {
					s.Added = difference(s, old)
					s.Resolved = difference(old, s)
				}
				current.record(group, key, s)
				regressed = regressed || len(s.Added) > 0
			}
		}
	}
	if compare && len(current.Results) != len(before.Results) {
		fail("incompatible baseline case set")
	}
	return current, regressed
}
