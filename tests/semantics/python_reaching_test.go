package semantics_test

import (
	"fmt"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=The branch, the join and the module exit each consume their own definitions.
// +link=component://docs/compiler/README.md
func TestPythonReachingCalls(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"branches", "def choose(flag):\n    if flag:\n        import first as lib\n        lib.run()\n    else:\n        import second as lib\n        lib.run()\n    lib.run()", []string{"4:first.py", "7:second.py", "8:first.py", "8:second.py"}},
		{"early return", "def choose(flag):\n    from first import run as f\n    if flag:\n        from second import run as f\n        return f()\n    return f()", []string{"5:second.py", "6:first.py"}},
		{"raise", "def choose(flag):\n    if flag:\n        raise ValueError()\n    else:\n        from second import run as f\n    return f()", []string{"6:second.py"}},
		{"unbound path", "def choose(flag):\n    if flag:\n        from first import run as f\n    f()", nil},
		{"unrelated loop", "def choose(items):\n    import first as lib\n    import second as lib\n    for item in items: pass\n    lib.run()", []string{"5:second.py"}},
		{"back edge", "def choose(flag):\n    from first import run as f\n    while flag:\n        f()\n        from second import run as f\n        continue\n    f()", []string{"4:first.py", "4:second.py", "7:first.py", "7:second.py"}},
		{"never entered", "def choose():\n    from first import run as f\n    while False:\n        from second import run as f\n    f()", []string{"5:first.py"}},
		{"handler sees partial writes", "def choose():\n    from first import run as f\n    try:\n        from second import run as f\n        raise ValueError()\n    except ValueError:\n        f()", []string{"7:first.py", "7:second.py"}},
		{"only success runs else", "def choose():\n    try:\n        from first import run as f\n    except ImportError:\n        from second import run as f\n    else:\n        f()\n    f()", []string{"7:first.py", "8:first.py", "8:second.py"}},
		{"unmatched escapes to outer", "def choose():\n    try:\n        try:\n            raise ValueError()\n        except KeyError:\n            from first import run as f\n    except:\n        from second import run as f\n    f()", []string{"9:first.py", "9:second.py"}},
		{"handler alias deleted on break", "def choose():\n    from first import run as f\n    while True:\n        try:\n            raise ValueError()\n        except ValueError as f:\n            break\n    f()", nil},
		{"handler alias shadows import", "def choose():\n    from first import run as f\n    try:\n        raise ValueError()\n    except ValueError as f:\n        f()", nil},
		{"ordinary handler picks one", "def choose():\n    from first import run as f\n    try:\n        raise ValueError()\n    except KeyError:\n        from second import run as f\n    except ValueError:\n        f()", []string{"8:first.py"}},
		{"subgroups share writes", "def choose():\n    from first import run as f\n    try:\n        raise ExceptionGroup('errors', [KeyError(),ValueError()])\n    except* KeyError:\n        from second import run as f\n    except* ValueError:\n        f()\n    f()", []string{"8:first.py", "8:second.py", "9:first.py", "9:second.py"}},
		{"subgroup failure is deferred", "def choose():\n    from first import run as f\n    try:\n        raise ExceptionGroup('errors', [KeyError(),ValueError()])\n    except* KeyError:\n        from second import run as f\n        raise RuntimeError()\n    except* ValueError:\n        f()\n    f()", []string{"10:first.py", "9:first.py", "9:second.py"}},
		{"subgroup match needed", "def choose():\n    try:\n        raise ValueError()\n    except* KeyError:\n        from first import run as f\n    except* ValueError:\n        from second import run as f\n    f()", []string{"8:first.py", "8:second.py"}},
		{"subgroup alias deleted", "def choose():\n    from first import run as f\n    try:\n        raise ValueError()\n    except* ValueError as f:\n        pass\n    f()", nil},
		{"multiple handlers", "def choose():\n    try:\n        raise ValueError()\n    except KeyError:\n        from first import run as f\n    except:\n        from second import run as f\n    f()", []string{"8:first.py", "8:second.py"}},
		{"handler alias deleted", "def choose():\n    from first import run as f\n    try:\n        raise ValueError()\n    except ValueError as f:\n        pass\n    f()", nil},
		{"finally sees pending return", "def choose(flag):\n    from first import run as f\n    try:\n        if flag:\n            from second import run as f\n            return\n    finally:\n        f()\n    f()", []string{"8:first.py", "8:second.py", "9:first.py"}},
		{"finally rewrites break", "def choose():\n    from first import run as f\n    while True:\n        try:\n            break\n        finally:\n            from second import run as f\n    f()", []string{"8:second.py"}},
		{"finally break overrides return", "def choose():\n    from first import run as f\n    while True:\n        try:\n            return\n        finally:\n            from second import run as f\n            break\n    f()", []string{"9:second.py"}},
		{"else skips sibling handler", "def choose():\n    try:\n        pass\n    except:\n        from first import run as f\n    else:\n        from second import run as f\n        raise ValueError()\n    f()", []string{"9:first.py"}},
		{"break through finally", "def choose(items):\n    from first import run as f\n    for item in items:\n        try:\n            break\n        finally:\n            pass\n    else:\n        from second import run as f\n    f()", []string{"10:first.py", "10:second.py"}},
		{"loop else", "def choose(items):\n    for item in items:\n        from first import run as f\n        break\n    else:\n        from second import run as f\n    f()", []string{"7:first.py", "7:second.py"}},
		{"while else", "def choose(flag):\n    while flag:\n        from first import run as f\n        continue\n    else:\n        from second import run as f\n    f()", []string{"7:second.py"}},
		{"nested break", "def choose(items):\n    from first import run as f\n    while True:\n        for item in items:\n            break\n        from second import run as f\n        break\n    f()", []string{"8:second.py"}},
		{"zero iterations", "def choose(items):\n    for item in items:\n        from first import run as f\n    f()", nil},
		{"killed", "def choose(flag):\n    from first import run as f\n    f = flag\n    f()", nil},
		{"deleted", "def choose():\n    from first import run as f\n    del f\n    f()", nil},
		{"copy before rebind", "def choose():\n    from first import run as f\n    saved = f\n    from second import run as f\n    saved()\n    f()", []string{"5:first.py", "6:second.py"}},
		{"function copies", "from first import run as a\nfrom second import run as b\ndef choose(flag):\n    f = a\n    f()\n    if flag:\n        f = b\n        f()\n    f()", []string{"5:first.py", "8:second.py", "9:first.py", "9:second.py"}},
		{"local replaces import", "from first import run\ndef run(): pass\ndef choose(): run()", []string{"3:app.py"}},
		{"same target", "def choose(flag):\n    if flag:\n        from first import run as f\n    else:\n        from first import run as f\n    f()", []string{"6:first.py"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, policy := range []*cg.AdmissionPolicy{nil, cg.AnalysisAdmission()} {
				g, _, err := cg.Analyze(t.Context(), "flow", []cg.Document{
					{Path: "app.py", Content: []byte(tc.src + "\n")},
					{Path: "first.py", Content: []byte("def run(): pass\n")},
					{Path: "second.py", Content: []byte("def run(): pass\n")},
				}, cg.Options{Admission: policy})
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, edge := range g.Relations() {
					if edge.Kind != cg.Calls {
						continue
					}
					target, _ := g.Node(edge.Target)
					got = append(got, fmt.Sprintf("%d:%s", edge.Location.Line, target.Location.Path))
				}
				slices.Sort(got)
				if !slices.Equal(got, tc.want) {
					t.Fatalf("calls %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestPythonReachingExports(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"try fallback", "try:\n    from first import run\nexcept ImportError:\n    from second import run\n", []string{"first.py", "second.py"}},
		{"finally export", "try:\n    from first import run\nfinally:\n    from second import run\n", []string{"second.py"}},
		{"join", "from first import run\nif flag:\n    from second import run\n", []string{"first.py", "second.py"}},
		{"unrelated loop", "from first import run\nfrom second import run\nfor item in items: pass\n", []string{"second.py"}},
		{"overwrite", "if flag:\n    from first import run\nfrom second import run\n", []string{"second.py"}},
		{"unreachable import", "while True:\n    break\n    from second import run\n", nil},
		{"loop exit", "from first import run\nwhile flag:\n    from second import run\n", []string{"first.py", "second.py"}},
		{"missing path", "if flag:\n    from first import run\n", nil},
		{"no normal exit", "from first import run\nraise ValueError()\n", nil},
		{"deleted", "from first import run\ndel run\n", nil},
		{"replaced declaration", "def run(): pass\nfrom second import run\n", []string{"second.py"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _, err := cg.Analyze(t.Context(), "exports", []cg.Document{
				{Path: "app.py", Content: []byte("from bridge import run\ndef main(): run()\n")},
				{Path: "bridge.py", Content: []byte(tc.src)},
				{Path: "first.py", Content: []byte("def run(): pass\n")},
				{Path: "second.py", Content: []byte("def run(): pass\n")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls {
					continue
				}
				target, _ := g.Node(edge.Target)
				got = append(got, target.Location.Path)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("downstream targets %v, want %v", got, tc.want)
			}
		})
	}
}

// +case=The class operand and the narrowed method use the same reaching import.
func TestPythonReachingGuard(t *testing.T) {
	g, _, err := cg.Analyze(t.Context(), "guard", []cg.Document{
		{Path: "app.py", Content: []byte("def choose(x, flag):\n    import first as lib\n    if flag:\n        import second as lib\n        if isinstance(x, lib.Event): x.send()\n")},
		{Path: "first.py", Content: []byte("class Event:\n    def send(self): pass\n")},
		{Path: "second.py", Content: []byte("class Event:\n    def send(self): pass\n")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, "MATCH (:Function {name:'choose'})-[:calls]->(target:Method) RETURN target.path AS path", nil)
	if len(rows) != 1 || rows[0]["path"] != "second.py" {
		t.Fatalf("narrowed calls %v", rows)
	}
}

// +case=Binding an import token does not also read the imported name.
func TestPythonImportNameIsDefinition(t *testing.T) {
	g, _, err := cg.Analyze(t.Context(), "future", []cg.Document{{Path: "app.py", Content: []byte("from __future__ import annotations\n")}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rows := query(t, g, "MATCH (n:ReadSite {name:'annotations'}) RETURN n", nil); len(rows) != 0 {
		t.Fatalf("unexpected reads %v", rows)
	}
}
