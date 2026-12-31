package evaluation_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

var corpusNames = flag.String("corpus", "", "pinned repositories: all or comma-separated names; empty skips network corpus")
var reportDir = flag.String("report-dir", "../../../.corpus-results", "corpus evidence output directory")
var baselineDir = flag.String("baseline-dir", "", "optional previously reviewed report directory for regression comparison")

type InputIdentity struct {
	Repository repository         `json:"repository"`
	Profile    string             `json:"profile"`
	Files      []oracle.InputFile `json:"files"`
}
type EvaluatorIdentity struct {
	SourceSHA256 string   `json:"sourceSHA256"`
	Toolchain    string   `json:"toolchain"`
	Dependencies []string `json:"dependencies"`
}
type SubjectIdentity struct {
	Revision     string `json:"revision"`
	DiffSHA256   string `json:"diffSHA256"`
	SourceSHA256 string `json:"sourceSHA256"`
	BuildInfo    string `json:"buildInfo"`
}
type artifactOrigin struct {
	SchemaVersion int    `json:"schemaVersion"`
	ReportSHA256  string `json:"reportSHA256"`
	GraphSHA256   string `json:"graphSHA256"`
}
type runReport struct {
	Delta             *evaluationDelta  `json:"delta,omitempty"`
	ReevaluatedFrom   *artifactOrigin   `json:"reevaluatedFrom,omitempty"`
	SchemaVersion     int               `json:"schemaVersion"`
	Input             InputIdentity     `json:"input"`
	Evaluator         EvaluatorIdentity `json:"evaluator"`
	Subject           SubjectIdentity   `json:"subject"`
	Status            string            `json:"status"`
	Error             string            `json:"error,omitempty"`
	Documents         int               `json:"documents"`
	OracleDiagnostics int               `json:"oracleDiagnostics,omitempty"`
	Regressions       []string          `json:"regressions,omitempty"`
	Projection        *projectionReport `json:"projection,omitempty"`
	Evaluation        *evaluation       `json:"evaluation,omitempty"`
}

func selectedRepositories(t testing.TB) []repository {
	t.Helper()
	repos, err := repositories(os.DirFS(projectsDir))
	if err != nil {
		t.Fatal(err)
	}
	selected := map[string]bool{}
	for _, name := range strings.Split(*corpusNames, ",") {
		selected[name] = true
	}
	for name := range selected {
		known := name == "all"
		for _, repo := range repos {
			known = known || name == repo.Name
		}
		if !known {
			t.Fatalf("unknown corpus repository %q", name)
		}
	}
	var result []repository
	for _, repo := range repos {
		if selected["all"] || selected[repo.Name] {
			result = append(result, repo)
		}
	}
	return result
}

// +case:id=go-corpus,expect=`Pinned source facts are measured against compiler facts, with gaps and unknowns retained`
func TestRepositories(t *testing.T) {
	if *corpusNames == "" {
		t.Skip("opt-in network corpus: make test-corpus")
	}
	for _, sourceDir := range []string{*baselineDir, *reevaluateDir} {
		if sourceDir == "" {
			continue
		}
		base, err := filepath.Abs(sourceDir)
		if err != nil {
			t.Fatal(err)
		}
		out, err := filepath.Abs(*reportDir)
		if err != nil {
			t.Fatal(err)
		}
		if resolved, err := filepath.EvalSymlinks(base); err == nil {
			base = resolved
		}
		if resolved, err := filepath.EvalSymlinks(out); err == nil {
			out = resolved
		}
		if base == out {
			t.Fatal("evidence source directory must differ from output directory")
		}
	}
	// Only reports produced by this invocation contribute to the scorecard.
	// Write a running snapshot first so an interrupted run cannot look complete.
	var reports []runReport
	for _, repo := range selectedRepositories(t) {
		reports = append(reports, runReport{Status: "not_run", Input: InputIdentity{Repository: repo}})
	}
	started := time.Now().UTC()
	writeScorecard(t, *reportDir, reports, started, false)
	t.Cleanup(func() { writeScorecard(t, *reportDir, reports, started, true) })
	for i := range reports {
		repo := reports[i].Input.Repository
		t.Run(repo.Name, func(t *testing.T) {
			r := &reports[i]
			r.Status = "error"
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			dir := filepath.Join(*reportDir, repo.Name)
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			*r = runReport{SchemaVersion: 3, Status: "error", Input: InputIdentity{Repository: repo, Profile: "linux/amd64 CGO_ENABLED=0; production packages; root module; -mod=readonly"}, Evaluator: EvaluatorIdentity{Toolchain: runtime.Version(), Dependencies: evaluatorDependencies(t)}}
			if repo.Language == "python" {
				r.Input.Profile = "CPython AST; reviewed bindings; UTF-8; source root=" + repo.SourceRoot
			}
			if repo.Language == "typescript" {
				r.Input.Profile = "TypeScript AST and static source bindings; original tsconfig; source workspaces only; no third-party packages; workspace root exports; profile=projects/typescript/" + repo.Name + "/profile.json"
			}
			if info, ok := debug.ReadBuildInfo(); ok {
				r.Subject.BuildInfo = info.String()
			}
			r.Subject.Revision = gitOutput(t, "rev-parse", "HEAD")
			diff := gitOutput(t, "diff", "HEAD", "--", ".", ":!tests", ":!docs", ":!AGENTS.md", ":!README.md", ":!README.zh-CN.md")
			r.Subject.DiffSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(diff)))
			r.Evaluator.SourceSHA256 = evaluatorHash(t, repo)
			r.Subject.SourceSHA256 = sourceHash(t)
			defer func() {
				writeJSON(t, filepath.Join(dir, "report.json"), r)
				if err := os.WriteFile(filepath.Join(dir, "summary.md"), []byte(renderSummary(*r)), 0644); err != nil {
					t.Error(err)
				}
			}()
			root := t.TempDir()
			if err := prepare(ctx, repo, root); err != nil {
				r.Error = err.Error()
				t.Fatal(err)
			}
			inputs := oracleInputs{Language: repo.Language, SourceRoot: repo.SourceRoot, ConfigDir: repo.file("")}
			o, docs, metadata, err := inputs.load(ctx, root)
			if metadata.Toolchain != "" {
				r.Evaluator.Toolchain += "; " + metadata.Toolchain
			}
			var entries map[string]workspaceEntry
			if err == nil && repo.Language == "typescript" {
				o.Workspaces, entries, err = workspaceEntries(root, repo.file("profile.json"), docs, metadata.WorkspacePaths)
				if len(metadata.WorkspacePaths) > 0 {
					r.Input.Profile += "; shared tsconfig paths"
				}
			}
			if err != nil {
				r.Error = err.Error()
				t.Fatal(err)
			}
			r.Input.Files, r.Documents = metadata.Files, len(docs)
			r.OracleDiagnostics = len(o.Diagnostics)
			writeJSON(t, filepath.Join(dir, "oracle.json"), o)
			var a observed
			var control *evaluation
			if *reevaluateDir != "" {
				a, r.Subject, r.ReevaluatedFrom, err = readObservation(filepath.Join(*reevaluateDir, repo.Name), r.Input)
			} else {
				a, control, r.Projection, err = observeRepository(ctx, o, repo.Commit, docs, entries)
			}
			if err != nil {
				r.Error = err.Error()
				t.Fatal(err)
			}
			writeJSON(t, filepath.Join(dir, "graph.json"), a)
			e := evaluate(o, a)
			if r.Projection != nil {
				r.Projection.Assessments[analysis.O2] = assess(analysis.O2, e)
			}
			if control != nil {
				if control.Verdict == "failed" {
					e.Verdict = "failed"
					t.Error("source-only control failed")
				}
				for k, m := range control.Measurements {
					if strings.HasPrefix(k, "boundary/") {
						e.Measurements["source_only/"+k] = m
					}
				}
			}
			r.Status, r.Evaluation = "measured", &e
			if *baselineDir != "" {
				data, err := os.ReadFile(filepath.Join(*baselineDir, repo.Name, "report.json"))
				if err != nil {
					r.Status = "error"
					r.Error = err.Error()
					t.Fatal(err)
				}
				var baseline runReport
				if err := json.Unmarshal(data, &baseline); err != nil {
					r.Status = "error"
					r.Error = err.Error()
					t.Fatal(err)
				}
				r.Regressions, err = compareBaseline(baseline, *r)
				if err != nil {
					r.Status = "error"
					r.Error = err.Error()
					t.Fatal(err)
				}
				r.Delta = changes(baseline, *r)
				if len(r.Regressions) > 0 {
					e.Verdict = "failed"
					t.Errorf("corpus regressions: %v", r.Regressions)
				}
			}
			t.Logf("%s; verdict=%s; evidence=%s", summary(e), e.Verdict, dir)
			if e.Verdict == "failed" {
				t.Error("corpus quality gate failed; inspect report.json")
			}
		})
	}
}

func gitOutput(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = "../../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func corpusOptions(module string) cg.Options {
	// The pinned TypeScript corpus alone has about 90k reference sites plus
	// declarations and other source items. Budget the published graph, not just
	// declarations; these evaluation limits do not change library defaults.
	return cg.Options{ModulePath: module, MaxDocuments: 2000, Resources: cg.ResourcePolicy{MaxNodes: 250000, MaxRelations: 500000}, MaxSourceBytes: 64 << 20, MaxResultRows: 500000, MaxResultBytes: 256 << 20}
}

func observeRepository(ctx context.Context, o *oracle.Snapshot, snapshot string, docs []cg.Document, entries map[string]workspaceEntry) (observed, *evaluation, *projectionReport, error) {
	opts := corpusOptions(o.Module)
	b, err := cg.NewBatch(snapshot, opts)
	if err != nil {
		return observed{}, nil, nil, err
	}
	a, err := observeSources(ctx, b, docs)
	if err != nil {
		return observed{}, nil, nil, err
	}
	var control *evaluation
	if len(entries) > 0 {
		source := evaluate(o, a)
		control = &source
		opts.Imports = workspaceResolution(entries, a.Facts)
		a, err = observeWorkspace(ctx, b, a, opts.Imports)
		if err != nil {
			return observed{}, nil, nil, err
		}
	}
	projection, err := measureProjection(ctx, opts, snapshot, a, o)
	return a, control, projection, err
}

func observe(ctx context.Context, module, snapshot string, docs []cg.Document) (observed, error) {
	builder, err := cg.NewBatch(snapshot, corpusOptions(module))
	if err != nil {
		return observed{}, err
	}
	return observeSources(ctx, builder, docs)
}
