package scheduler

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// +case=Match a literal name, including punctuation, and leave every miss
// eligible for the semantic scan. Component entries still take precedence.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerTextSearch(t *testing.T) {
	paths := []string{"a", "b", "c", "entry", "z"}
	scan, err := NewCallerScan(t.Context(), paths, []string{"entry"}, "z", "a.b", nil)
	if err != nil {
		t.Fatal(err)
	}
	var reads []string
	read := func(name string) ([]byte, error) {
		reads = append(reads, name)
		return []byte(map[string]string{"a": "axb", "b": "a.b_suffix", "c": "call(a.b)"}[name]), nil
	}
	if err := scan.Search(t.Context(), read); err != nil || len(reads) != 0 || scan.Next() != "entry" {
		t.Fatalf("entry: %v %v", reads, err)
	}
	scan.Commit()
	if err := scan.Search(t.Context(), read); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reads, []string{"a", "b", "c"}) || !slices.Equal(scan.Pending(), []string{"c", "a", "b", "z"}) || !slices.Equal(paths, []string{"a", "b", "c", "entry", "z"}) {
		t.Fatalf("reads=%v pending=%v catalog=%v", reads, scan.Pending(), paths)
	}
}

func TestCallerTextSearchLimits(t *testing.T) {
	paths := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}
	for _, tc := range []struct {
		name        string
		size, reads int
		cancel      bool
	}{
		{"documents", 1, 8, false}, {"bytes", 1 << 20, 1, false}, {"cancel", 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			scan, err := NewCallerScan(ctx, paths, nil, "j", "save", nil)
			if err != nil {
				t.Fatal(err)
			}
			reads := 0
			err = scan.Search(ctx, func(name string) ([]byte, error) {
				reads++
				if tc.cancel {
					cancel()
				}
				return make([]byte, tc.size), nil
			})
			if !errors.Is(err, ctx.Err()) || reads != tc.reads || !slices.Equal(scan.Pending(), paths) {
				t.Fatalf("reads=%d pending=%v err=%v", reads, scan.Pending(), err)
			}
		})
	}
}
