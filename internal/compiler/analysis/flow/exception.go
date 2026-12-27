package flow

import "github.com/compforge/codegraph/internal/compiler/ir"

// Return operands are evaluated before cleanup. They contribute to the
// summary only if cleanup can finish without replacing the return.
type returnExits struct {
	jumps
	results []ir.Span
	missing bool
}

func (r returnExits) uniqueResults() []ir.Span {
	if len(r.results) < 2 {
		return r.results
	}
	seen := make(map[ir.Span]bool)
	out := r.results[:0]
	for _, site := range r.results {
		if !seen[site] {
			seen[site] = true
			out = append(out, site)
		}
	}
	return out
}

// +spec=An implicit exception can observe the entry state or any state
// after a mutation. End the block before a later write can kill that state.
// +link=component://docs/compiler/analysis.md#异常控制流
func (b *builder) mayThrow(at int, dst targets) int {
	if dst.throws == nil || at < 0 {
		return at
	}
	dst.throws.add(at)
	return b.Next(at)
}

func (b *builder) protected(at int, region *ir.FlowTry, outer targets) int {
	if b.err = b.graph.ChargeFlow(len(region.Handlers)); b.err != nil {
		return -1
	}
	if len(region.Finally) == 0 {
		return b.handle(at, region, outer)
	}
	var breaks, continues, throws jumps
	var returns returnExits
	pending := targets{breaks: &breaks, continues: &continues, throws: &throws, returns: &returns}
	normal := b.handle(at, region, pending)
	if b.err != nil {
		return -1
	}

	// Keep continuations separate through cleanup. A jump in finally goes
	// directly to the enclosing targets and supersedes the pending exit.
	if b.expansion == nil {
		b.expansion = newExpansion()
		defer func() { b.expansion = nil }()
	}
	normal = b.sequence(b.mayThrow(normal, outer), region.Finally, outer)
	b.resume(region, outer, ir.Break, breaks, outer.breaks)
	b.resume(region, outer, ir.Continue, continues, outer.continues)
	b.resume(region, outer, ir.Throw, throws, outer.throws)
	if b.resume(region, outer, ir.Return, returns.jumps, &outer.returns.jumps) {
		outer.returns.results = append(outer.returns.results, returns.results...)
		outer.returns.missing = outer.returns.missing || returns.missing
	}
	return normal
}

type expansion struct {
	reads  map[ir.FlowAccess]int
	routes map[cleanupRoute]continuation
}

func newExpansion() *expansion {
	return &expansion{reads: make(map[ir.FlowAccess]int), routes: make(map[cleanupRoute]continuation)}
}

type continuation struct {
	entry   int
	resumes bool
}

type cleanupRoute struct {
	region *ir.FlowTry
	outer  targets
	kind   ir.JumpKind
}

// +why=Inside a repeated finally, an abrupt exit discards the incoming
// continuation. Reuse the same cleanup entry when all destinations match,
// so a chain of nested finalizers does not double in size at every level.
// +case=component://internal/compiler/analysis/flow/exception_test.go
func (b *builder) resume(region *ir.FlowTry, outer targets, kind ir.JumpKind, from jumps, to *jumps) bool {
	if len(from) == 0 || b.err != nil {
		return false
	}
	key := cleanupRoute{region, outer, kind}
	if route, ok := b.expansion.routes[key]; ok {
		for _, at := range from {
			b.Connect(at, route.entry)
		}
		return route.resumes
	}
	entry := from.join(b, -1)
	// The original snapshot still observes every execution. A separate
	// read can witness the value carried to a normal successor only.
	prior := b.pendingAbrupt
	b.pendingAbrupt = true
	end := b.sequence(b.mayThrow(entry, outer), region.Finally, outer)
	b.pendingAbrupt = prior
	to.add(end)
	b.expansion.routes[key] = continuation{entry, end >= 0}
	return end >= 0
}

// Only exceptions from Body select a handler. Exceptions from a filter,
// handler or else propagate out, through the same pending cleanup.
func (b *builder) handle(at int, region *ir.FlowTry, dst targets) int {
	body := dst
	var exceptions jumps
	if len(region.Handlers) > 0 {
		body.throws = &exceptions
	}
	end := b.sequence(b.mayThrow(at, body), region.Body, body)
	if len(region.Else) > 0 {
		end = b.sequence(b.mayThrow(end, dst), region.Else, dst)
	}
	miss := exceptions.join(b, -1)
	if region.MatchSubgroups {
		return b.Join(end, b.subgroups(miss, region.Handlers, dst))
	}
	for _, handler := range region.Handlers {
		if miss < 0 || b.err != nil {
			break
		}
		miss = b.sequence(b.mayThrow(miss, dst), handler.Filter, dst)
		if miss < 0 {
			break
		}
		entry := miss
		if handler.CatchAll {
			miss = -1
		} else {
			entry = b.Next(miss)
			miss = b.Next(miss)
		}
		end = b.Join(end, b.sequence(entry, handler.Body, dst))
	}
	dst.throws.add(miss)
	return end
}

// +spec=Repeated copies of finally or a subgroup handler share each
// source read. Merge incoming evidence at the read without feeding that
// state back into the distinct continuations.
// +case=component://tests/semantics/python_reaching_test.go
func (s *expansion) read(b *builder, at int, a ir.FlowAccess) int {
	read, ok := s.reads[a]
	if !ok {
		read = b.Next(at)
		b.Blocks[read].Accesses = append(b.Blocks[read].Accesses, a)
		s.reads[a] = read
	} else {
		b.Connect(at, read)
	}
	return b.Next(at)
}

// +spec=Subgroups are matched in order. A handler failure is deferred
// until later handlers have seen the remainder and the preceding writes.
// Only a path with a match and no deferred failure can finish normally.
// +link=component://docs/compiler/analysis.md#异常控制流
func (b *builder) subgroups(unmatched int, handlers []ir.FlowHandler, dst targets) int {
	if b.expansion == nil {
		b.expansion = newExpansion()
		defer func() { b.expansion = nil }()
	}
	matched, failed := -1, -1
	for _, h := range handlers {
		if b.err != nil {
			return -1
		}
		// A failing filter aborts dispatch. Each incoming path can skip
		// this handler, even when a previous subgroup already matched.
		filter := func(at int) int {
			if at < 0 {
				return -1
			}
			return b.sequence(b.mayThrow(b.Next(at), dst), h.Filter, dst)
		}
		unmatched, matched, failed = filter(unmatched), filter(matched), filter(failed)
		var raised jumps
		handler := dst
		handler.throws = &raised
		run := func(at int) int {
			if at < 0 {
				return -1
			}
			return b.sequence(b.mayThrow(b.Next(at), handler), h.Body, handler)
		}
		hit := run(b.Join(unmatched, matched))
		matched = b.Join(matched, hit)
		failed = b.Join(failed, run(failed))
		failed = raised.join(b, failed)
	}
	// Even a successful handler may leave an unmatched remainder.
	dst.throws.add(unmatched)
	dst.throws.add(failed)
	dst.throws.add(matched)
	if matched < 0 {
		return -1
	}
	return b.Next(matched)
}
