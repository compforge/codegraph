package analysis_test

import (
	"testing"

	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Omitting roots never silently requests repository-wide coverage.
// The declaration identity stays the same when changing the call direction.
// +link=component://docs/analysis.md#选择分析目标
func TestRequestRoots(t *testing.T) {
	component := analysis.ComponentRoot(".")
	symbol := analysis.SymbolRoot("api.ts", 0)
	doc := analysis.DocumentRoot("config.json")
	for _, req := range []analysis.Request{
		{Goal: analysis.AllDocuments},
		{Goal: analysis.Dependencies, Roots: []analysis.Root{component, doc}},
		{Goal: analysis.AllDocuments, Roots: []analysis.Root{doc}},
		{Goal: analysis.Callers, Roots: []analysis.Root{symbol, doc, component}},
		{Goal: analysis.Callees, Roots: []analysis.Root{symbol}},
	} {
		if err := req.Validate(); err != nil {
			t.Errorf("request %+v: %v", req, err)
		}
	}
	for _, req := range []analysis.Request{
		{},
		{Goal: analysis.Goal(255), Roots: []analysis.Root{doc}},
		{Roots: []analysis.Root{analysis.DocumentRoot("../api.ts")}},
		{Roots: []analysis.Root{symbol}},
		{Goal: analysis.Callers},
		{Goal: analysis.Callees, Roots: []analysis.Root{component}},
		{Roots: []analysis.Root{analysis.DocumentRoot(".")}},
		{Roots: []analysis.Root{analysis.ComponentRoot("../app")}},
		{Goal: analysis.Callees, Roots: []analysis.Root{doc, symbol}},
		{Goal: analysis.Callers, Roots: []analysis.Root{symbol, symbol}},
		{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("api.ts", -1)}},
	} {
		if err := req.Validate(); err == nil {
			t.Errorf("accepted invalid request %+v", req)
		}
	}
}
