package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// +case=Field boundaries, signed offsets and arbitrary source bytes survive encoding.
// +link=component://docs/resource.md#结构化身份与图-id
func TestKeyEncoding(t *testing.T) {
	got := NewEncoder("x").AppendString("\x00\xff").AppendInt(-1).AppendInt(64).Sum("node:")
	// Unsigned lengths, raw bytes and signed varints in field order.
	want := sha256.Sum256([]byte{1, 'x', 2, 0, 255, 1, 128, 1})
	if got != "node:"+hex.EncodeToString(want[:]) {
		t.Fatal(got)
	}

	prefix := strings.Repeat("p", 100)
	if id := NewEncoder("x").Sum(prefix); !strings.HasPrefix(id, prefix) || len(id) != len(prefix)+64 {
		t.Fatal(id)
	}
	ids := map[string]bool{}
	for _, fields := range [][3]string{
		{"x", "a", "bc"}, {"x", "ab", "c"}, {"xa", "b", "c"}, {"x", "", "abc"},
		{"x", "abc", ""}, {"x", "\xff", ""}, {"x", "\uFFFD", ""},
		{"x", strings.Repeat("a", 1024), "b"}, {"x", strings.Repeat("a", 1024), "c"},
	} {
		id := NewEncoder(fields[0]).AppendString(fields[1]).AppendString(fields[2]).Sum("")
		if ids[id] {
			t.Fatalf("duplicate encoding for %q", fields)
		}
		ids[id] = true
	}
}

func BenchmarkEncoder(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		NewEncoder("declaration").AppendString("lib/api.go").AppendString("Function").AppendString("Run").AppendInt(32).Sum("node:")
	}
}
