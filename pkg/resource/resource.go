// Package resource defines the lifetime of intermediate analysis data.
// The owner decides when to prepare or release data. Implementations need
// not support concurrent use.
package resource

import "context"

// Resource owns working data. Release drops the owner's references once
// all borrowers are done. It is safe to call repeatedly and leaves results
// transferred to other owners intact.
type Resource interface {
	Release()
}

// Analyzer prepares a typed result for fixed inputs. A successful result,
// even an empty one, is reused until released. Cancellation is checked
// even on a cache hit. Cached results must not retain a request's context.
// Failed attempts never expose partial results.
// An Analyzer that also implements Resource can recompute after Release
// while its inputs remain valid.
type Analyzer interface {
	Analyze(ctx context.Context) error
}
