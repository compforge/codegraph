package evaluation_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

func fixtureRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files["go.mod"] = "module example.org/corpus\n\ngo 1.26.0\n"
	for name, source := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(source), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// +spec=`Removing emitted facts cannot shrink the oracle denominator or turn unknown dispatch into a pass`
func TestIndependentOracleAndScoring(t *testing.T) {
	root := fixtureRoot(t, map[string]string{
		"p.go": `package corpus
type Box[T any] struct { Value T }
type Runner interface { Run() }
func Target() {}
func Wrong() {}
func Entry(r Runner) { Target(); f:=Target; f(); r.Run() }
var A,B = 1,2
`,
		"ignored_test.go":     "package corpus\nfunc OnlyInTest() {}\n",
		"platform_windows.go": "package corpus\nfunc WindowsOnly() {}\n",
	})
	o, docs, inventory, err := oracle.LoadGo(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || len(inventory) != 3 {
		t.Fatal(docs, inventory)
	}
	var dynamic, grouped int
	for _, c := range o.Calls {
		if c.Class == "runtime_dispatch" {
			dynamic++
		}
	}
	for _, d := range o.Declarations {
		if d.Reason == "multi_name_value_declaration" {
			grouped++
		}
	}
	if dynamic != 2 || grouped != 2 {
		t.Fatalf("dynamic=%d grouped=%d", dynamic, grouped)
	}
	a, err := observe(context.Background(), o.Module, "fixture", docs)
	if err != nil {
		t.Fatal(err)
	}
	e := evaluate(o, a)
	if e.Bindings[cg.Calls].Expected != 1 || e.Bindings[cg.Calls].Hit != 1 || e.Bindings[cg.Calls].tier(cg.Exact).Other != 0 {
		t.Fatal(e.Bindings)
	}
	var wrong cg.Node
	for _, n := range a.Nodes {
		if n.Name == "Wrong" {
			wrong = n
		}
	}
	mutated := a
	mutated.Relations = append([]cg.Relation(nil), a.Relations...)
	for i, r := range mutated.Relations {
		if r.Kind == cg.Calls && r.Confidence == cg.Exact {
			mutated.Relations[i].Target = wrong.ID
		}
	}
	bad := evaluate(o, mutated)
	if bad.Bindings[cg.Calls].tier(cg.Exact).Other != 1 || bad.Verdict != "failed" {
		t.Fatal(bad.Bindings)
	}
	empty := evaluate(o, observed{})
	if empty.Measurements["declarations/all"].Expected != e.Measurements["declarations/all"].Expected || empty.Bindings[cg.Calls].Expected != 1 || empty.Bindings[cg.Calls].SilentMissing != 1 {
		t.Fatal(empty)
	}
	if empty.Measurements["declarations/all"].Found != 0 {
		t.Fatal(empty)
	}
}

// +case=Each Go literal owns its own generic call. Swapping the callers
// must fail occurrence matching even if target recall stays perfect.
// +link=component://docs/verifier/go.md#go-评分口径
func TestGoLiteralCallOwners(t *testing.T) {
	root := fixtureRoot(t, map[string]string{
		"target.go": "package corpus\nfunc convert[T any](x T) T {return x}",
		"user.go": `package corpus
func build() []func() int {
 return []func() int{
  func() int { return convert[int](1) },
  func() int { return convert[int](2) },
 }
}`,
	})
	o, docs, _, err := oracle.LoadGo(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	a, err := observe(t.Context(), o.Module, "literal", docs)
	if err != nil {
		t.Fatal(err)
	}
	var calls []int
	for i, r := range a.Relations {
		if r.Kind == cg.Calls {
			calls = append(calls, i)
		}
	}
	if len(calls) != 2 {
		t.Fatal(calls)
	}
	const key = "relation_occurrences/calls"
	if m := evaluate(o, a).Measurements[key]; m == nil || m.Expected != 2 || m.Found != 2 || m.Unexpected != 0 {
		t.Fatal(m)
	}
	x, y := &a.Relations[calls[0]], &a.Relations[calls[1]]
	x.Source, y.Source = y.Source, x.Source
	if m := evaluate(o, a).Measurements[key]; m.Found != 0 || m.Unexpected != 2 {
		t.Fatal(m)
	}
}

func TestOracleLoadFailureIsNotEmptyGroundTruth(t *testing.T) {
	root := fixtureRoot(t, map[string]string{"p.go": "package corpus\nfunc Broken(){ missing() }\n"})
	if _, _, _, err := oracle.LoadGo(context.Background(), root); err == nil {
		t.Fatal("invalid package accepted as oracle")
	}
}

func TestArchiveRejectsEscapeAndLinks(t *testing.T) {
	for _, h := range []*tar.Header{{Name: "root/../escape", Mode: 0644, Typeflag: tar.TypeReg}, {Name: "root/link", Linkname: "/tmp", Typeflag: tar.TypeSymlink}} {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		if err := unpack(buf.Bytes(), t.TempDir()); err == nil {
			t.Fatalf("accepted %s", h.Name)
		}
	}
}

func TestOracleDistinguishesFieldKeysAndNestedCalls(t *testing.T) {
	root := fixtureRoot(t, map[string]string{
		"p.go": `package corpus
type Role string
type Message struct { Role Role }
func New() Message { return Message{Role: Role("user")} }
func (Message) Done() {}
func Entry() { New().Done() }
`,
		"lib/lib.go": "package lib\nfunc Work() {}\n",
		"use.go":     "package corpus\nimport other \"example.org/corpus/lib\"\nfunc Use(){ other.Work() }\n",
	})
	o, _, _, err := oracle.LoadGo(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	var fieldKey, nestedCall, imported bool
	for _, r := range o.References {
		if r.Name == "Role" && o.Declarations[r.Target].Kind == cg.Field {
			fieldKey = true
		}
	}
	for _, c := range o.Calls {
		if c.Name == "Done" {
			nestedCall = o.Declarations[c.Target].Name == "Done"
		}
		if c.Name == "Work" {
			imported = o.Declarations[c.Target].Span.Path == "lib/lib.go"
		}
	}
	if !fieldKey || !nestedCall || !imported {
		t.Fatalf("field=%v nested=%v import=%v", fieldKey, nestedCall, imported)
	}
}

func TestArchiveRegularFileLinks(t *testing.T) {
	for _, target := range []string{"AGENTS.md", "../escape", "folder"} {
		t.Run(target, func(t *testing.T) {
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			headers := []*tar.Header{
				{Name: "root/CLAUDE.md", Linkname: target, Typeflag: tar.TypeSymlink},
				{Name: "root/AGENTS.md", Size: 3, Mode: 0644, Typeflag: tar.TypeReg},
				{Name: "root/folder", Mode: 0755, Typeflag: tar.TypeDir},
			}
			for _, h := range headers {
				if err := tw.WriteHeader(h); err != nil {
					t.Fatal(err)
				}
				if h.Typeflag == tar.TypeReg {
					if _, err := tw.Write([]byte("doc")); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			err := unpack(buf.Bytes(), root)
			if target != "AGENTS.md" {
				if err == nil {
					t.Fatal("unsafe link accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(filepath.Join(root, "CLAUDE.md"))
			if err != nil || string(content) != "doc" {
				t.Fatal(string(content), err)
			}
		})
	}
}
