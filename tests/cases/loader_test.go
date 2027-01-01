package cases

import (
	"strings"
	"testing"
	"testing/fstest"
)

// +case=Selecting an SDK case keeps reference inputs out of the analyzed snapshot.
// +link=component://docs/verifier/cases.md#固定语义场景
func TestCaseInputs(t *testing.T) {
	const id = "typescript/imports/demo"
	f := fstest.MapFS{
		id + "/case.toml": {Data: []byte(`description = "sample"
diagnostics = []
[oracle]
calls = 0
references = 3
propertyTargets = 2
symbolPairs = 1
`)},
		id + "/main.ts":                      {Data: []byte("export const x=1")},
		id + "/oracle/profile.json":          {Data: []byte("{}")},
		"typescript/imports/demo2/case.toml": {Data: []byte("ignored")},
	}
	selected, err := Select(f, "typescript", id+"/")
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || selected[0].ID != id {
		t.Fatalf("selection: %+v", selected)
	}
	c := selected[0]
	if c.Oracle == nil || *c.Oracle.Calls != 0 || c.Oracle.References == nil || *c.Oracle.References != 3 ||
		c.Oracle.PropertyTargets == nil || *c.Oracle.PropertyTargets != 2 ||
		c.Oracle.SymbolPairs == nil || *c.Oracle.SymbolPairs != 1 {
		t.Fatalf("oracle: %+v", c.Oracle)
	}
	docs, err := c.LoadDocuments(f)
	if err != nil || len(docs) != 1 || docs[0].Path != "main.ts" {
		t.Fatalf("inputs=%v err=%v", docs, err)
	}
	if _, err := Select(f, "go", id); err == nil {
		t.Fatal("conflicting language matched")
	}
}

func TestOracleContract(t *testing.T) {
	for _, body := range []string{"", "calls=-1", "calls=1\nreferences=-1", "calls=1\npropertyTargets=-1", "calls=1\nsymbolPairs=-1", "calls=1\nunknown=42"} {
		data := []byte("description='demo'\ndiagnostics=[]\n[oracle]\n" + body)
		const name = "go/calls/x/case.toml"
		if _, err := Select(fstest.MapFS{name: {Data: data}}, "", ""); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("oracle %q: %v", body, err)
		}
	}
}

func TestPrefixContract(t *testing.T) {
	const name = "typescript/types/demo/case.toml"
	for _, body := range []string{"", "documents=['app.ts']", "[[prefix.relations]]\nkind='aliases'"} {
		data := []byte("description='demo'\ndiagnostics=[]\n[prefix]\n" + body)
		if _, err := Select(fstest.MapFS{name: {Data: data}}, "", ""); err == nil || !strings.Contains(err.Error(), "prefix requires") {
			t.Fatalf("prefix %q: %v", body, err)
		}
	}
}
