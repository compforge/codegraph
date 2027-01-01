package scheduler

import (
	"context"
	"fmt"

	"github.com/yackey-labs/gripgrep/match"
)

// Search only the fallback order, in small windows. A match can move one
// source forward. A miss never removes it from the reference index.
// A nil buffer ends the window without advancing the scan.
// +spec=Text affects extraction order only. An alias may hide every occurrence of the subject name.
// +link=component://docs/scheduler.md#反向查找调用者
func (s *CallerScan) Search(ctx context.Context, read func(string) ([]byte, error)) error {
	if s.HasPriority() || s.symbol == "" || len(s.paths) > s.fallbackSize || len(s.paths) < 2 {
		return nil
	}
	if s.matcher == nil {
		m, err := match.New(match.Config{Patterns: []string{s.symbol}, Fixed: true, Word: true})
		if err != nil {
			return fmt.Errorf("compile caller search: %w", err)
		}
		s.matcher = m
	}
	// Limit work ahead of the next publication. The final document can
	// cross the byte threshold but is still subject to the session limits.
	const maxFiles = 8
	const maxBytes = 1 << 20
	count, size := 0, 0
	for i, name := range s.paths {
		if _, ok := s.pending[name]; s.pending != nil && !ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := read(name)
		if err != nil {
			return err
		}
		if data == nil {
			return nil
		}
		if s.matcher.Verify(data) {
			if count > 0 {
				copy(s.paths[1:i+1], s.paths[:i])
				s.paths[0] = name
			}
			break
		}
		count++
		size += len(data)
		if count == maxFiles || size >= maxBytes {
			break
		}
	}
	return ctx.Err()
}
