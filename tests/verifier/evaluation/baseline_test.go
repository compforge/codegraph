package evaluation_test

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

func evaluatorHash(t *testing.T, repo repository) string {
	t.Helper()
	h := sha256.New()
	// A real project never consumes the language cases or the profiles
	// of other projects. Include its reviewed answers and compiler inputs.
	for _, directory := range []string{".", "../oracle", repo.file("")} {
		err := filepath.WalkDir(directory, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if name != directory && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata" || d.Name() == "__pycache__" || d.Name() == "node_modules") {
					return filepath.SkipDir
				}
				return nil
			}
			if name == "case_oracles_test.go" {
				return nil
			}
			switch filepath.Ext(name) {
			case ".go", ".toml", ".json", ".py", ".mjs":
			default:
				return nil
			}
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%s\x00%x\n", filepath.ToSlash(name), sha256.Sum256(data))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func sourceHash(t *testing.T) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir("../../..", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel("../../..", name)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel != "." && (strings.HasPrefix(d.Name(), ".") || rel == "tests") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") && rel != "go.mod" && rel != "go.sum" && rel != "VERSION" {
			return nil
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%x\n", filepath.ToSlash(rel), sha256.Sum256(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// Baselines are explicit, reviewed artifacts. Never refresh them during a test
// run: changing the oracle, profile or input changes what a score means.
func compareBaseline(base, current runReport) ([]string, error) {
	if base.Status != "measured" || current.Status != "measured" || base.Evaluation == nil || current.Evaluation == nil {
		return nil, fmt.Errorf("baseline comparison requires two measured runs")
	}
	if base.SchemaVersion != current.SchemaVersion {
		return nil, fmt.Errorf("baseline schema mismatch; explicitly re-evaluate artifacts with the same schema")
	}
	if !reflect.DeepEqual(base.Input, current.Input) {
		return nil, fmt.Errorf("baseline input identity mismatch")
	}
	if !reflect.DeepEqual(base.Evaluator, current.Evaluator) {
		return nil, fmt.Errorf("baseline evaluator identity mismatch")
	}
	// +spec=Another recovered reference must not cancel a lost use site.
	// +link=component://docs/verifier/corpus.md#回归与语料维护
	type missingDependency struct {
		kind   string
		site   oracle.Site
		target string
	}
	missing := func(e *evaluation) map[missingDependency]bool {
		out := map[missingDependency]bool{}
		for _, f := range e.Findings {
			if f.Boundary != "" && f.Boundary != "same_document" && strings.HasPrefix(f.Category, "missing_target/references/") {
				out[missingDependency{"reference", f.Site, f.Expected}] = true
			} else if f.Category == "missing_symbol_pair" {
				out[missingDependency{"symbol pair", f.Site, f.Expected}] = true
			}
		}
		return out
	}
	var regressions []string
	priorMissing := missing(base.Evaluation)
	for use := range missing(current.Evaluation) {
		if !priorMissing[use] {
			regressions = append(regressions, fmt.Sprintf("lost cross-document %s %s -> %s", use.kind, use.site.Key(), use.target))
		}
	}
	for key, prior := range base.Evaluation.Measurements {
		now := current.Evaluation.Measurements[key]
		// +spec=Call evidence is conditional on a correct call. The call
		// denominator stays fixed, but newly recovered calls need evidence too.
		// +link=component://docs/verifier/corpus.md#回归与语料维护
		if prefix, ok := strings.CutSuffix(key, "/call_evidence"); ok {
			before, after := base.Evaluation.Measurements[prefix+"/calls"], current.Evaluation.Measurements[prefix+"/calls"]
			if before == nil || after == nil || now == nil || prior.Expected != before.Found || now.Expected != after.Found || prior.Found > prior.Expected || now.Found > now.Expected {
				return nil, fmt.Errorf("call evidence population mismatch: %s", key)
			}
			if now.Expected-now.Found > prior.Expected-prior.Found {
				regressions = append(regressions, key+": more calls without complete evidence")
			}
		} else if now == nil || now.Expected != prior.Expected {
			return nil, fmt.Errorf("oracle denominator changed: %s", key)
		}
		if now.Found < prior.Found {
			regressions = append(regressions, key+": fewer facts recovered")
		}
		if now.Unexpected > prior.Unexpected {
			regressions = append(regressions, key+": more unexpected facts")
		}
	}
	for kind, prior := range base.Evaluation.Bindings {
		now := current.Evaluation.Bindings[kind]
		if now == nil || now.Expected != prior.Expected {
			return nil, fmt.Errorf("binding denominator changed: %s", kind)
		}
		if now.Hit < prior.Hit {
			regressions = append(regressions, string(kind)+": fewer correct targets")
		}
		if now.tier(cg.Exact).Other > prior.tier(cg.Exact).Other {
			regressions = append(regressions, string(kind)+": more incorrect exact targets")
		}
		if now.otherTargets() > prior.otherTargets() || now.MaxTargets > prior.MaxTargets {
			regressions = append(regressions, string(kind)+": target-set expansion needs review")
		}
		if now.SilentMissing > prior.SilentMissing {
			regressions = append(regressions, string(kind)+": more silent target gaps")
		}
	}
	sort.Strings(regressions)
	return regressions, nil
}

func TestBaselineRejectsDriftAndDetectsLoss(t *testing.T) {
	base := runReport{SchemaVersion: 3, Status: "measured", Evaluator: EvaluatorIdentity{SourceSHA256: "same"}, Evaluation: &evaluation{Measurements: map[string]*measurement{"declarations/all": {Expected: 10, Found: 9}}, Bindings: map[cg.RelationKind]*bindings{cg.Calls: {Expected: 3, Hit: 3}}}}
	current := base
	current.Evaluation = &evaluation{Measurements: map[string]*measurement{"declarations/all": {Expected: 10, Found: 8}}, Bindings: map[cg.RelationKind]*bindings{cg.Calls: {Expected: 3, Hit: 2}}}
	r, err := compareBaseline(base, current)
	if err != nil || len(r) != 2 {
		t.Fatal(r, err)
	}
	current.Evaluator.SourceSHA256 = "different"
	if _, err := compareBaseline(base, current); err == nil {
		t.Fatal("accepted a different oracle")
	}
}

func TestBaselineTracksEvidenceForRecoveredCalls(t *testing.T) {
	report := func(expected, hits, total, supported int) runReport {
		return runReport{Status: "measured", Evaluation: &evaluation{Measurements: map[string]*measurement{
			"boundary/cross_workspace/calls":         {Expected: expected, Found: hits},
			"boundary/cross_workspace/call_evidence": {Expected: total, Found: supported},
		}}}
	}
	if r, err := compareBaseline(report(1, 0, 0, 0), report(1, 1, 1, 0)); err != nil || len(r) == 0 {
		t.Fatal(r, err)
	}
	base := report(3, 1, 1, 1)
	if r, err := compareBaseline(base, report(3, 2, 2, 2)); err != nil || len(r) > 0 {
		t.Fatal(r, err)
	}
	if r, err := compareBaseline(base, report(3, 2, 2, 1)); err != nil || len(r) == 0 {
		t.Fatal(r, err)
	}
	for _, bad := range []runReport{report(3, 2, 1, 1), report(4, 2, 2, 2)} {
		if _, err := compareBaseline(base, bad); err == nil {
			t.Fatal("accepted a changed population")
		}
	}
}

// +case=Swap two references to one declaration without changing the recall or document dependency.
func TestBaselineDetectsLostReferenceSite(t *testing.T) {
	first, second := oracle.Site{Path: "view.ts", Start: 1, End: 5}, oracle.Site{Path: "view.ts", Start: 17, End: 21}
	o := &oracle.Snapshot{Declarations: map[string]oracle.Declaration{"item": {Span: oracle.Site{Path: "model.ts"}}}, References: map[string]oracle.Occurrence{}}
	for _, s := range []oracle.Site{first, second} {
		o.References[s.Key()] = oracle.Occurrence{Site: s, Target: "item", Class: "internal"}
	}
	report := func(hit oracle.Site) runReport {
		a := observed{Relations: []cg.Relation{{Kind: oracle.References, Location: cg.Location{Path: hit.Path, StartByte: hit.Start, EndByte: hit.End}, Target: "node", Confidence: cg.Exact}}}
		e := &evaluation{Measurements: map[string]*measurement{}, Bindings: map[cg.RelationKind]*bindings{}, Unassessed: map[string]int{}}
		refs := compareBindings(e, oracle.References, o, map[string]string{"node": "item"}, a)
		measureBoundaries(e, o, refs, nil, map[dependency]bool{{hit.Path, "item"}: true}, nil)
		return runReport{Status: "measured", Evaluation: e}
	}
	before, after := report(first), report(second)
	if got, err := compareBaseline(before, before); err != nil || len(got) > 0 {
		t.Fatal(got, err)
	}
	if got, err := compareBaseline(before, after); err != nil || len(got) != 1 || !strings.Contains(got[0], first.Key()) {
		t.Fatal(got, err)
	}
}
