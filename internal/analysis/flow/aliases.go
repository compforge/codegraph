package flow

import "github.com/compforge/codegraph/internal/ir"

// +spec=A copy connects potential receivers, never an object spread or
// a member read. Only components with a reachable write need an index.
// +link=component://docs/analysis.md#成员值流
func groupReceivers(g *ir.Graph, idx *ir.MemberFlow, values *ir.ValueFlow, definitions []ir.FlowAccess, loads map[ir.Span]ir.FlowVariable, written map[ir.FlowVariable][]ir.MemberWrite) error {
	neighbors := map[ir.FlowVariable][]ir.FlowVariable{}
	for _, def := range definitions {
		input, ok := values.WriteSources[def.Span]
		if !ok {
			if values.Values[def.Span].Op != ir.AliasValue {
				continue
			}
			input = def.Span
		}
		choice := false
		work := []ir.Span{input}
		for len(work) > 0 {
			site := work[len(work)-1]
			work = work[:len(work)-1]
			if err := g.ChargeFlow(1); err != nil {
				return err
			}
			expr := values.Values[site]
			switch expr.Op {
			case ir.AliasValue, ir.ErasedValue, ir.AssertedValue:
				// A static type change leaves the receiver identity intact.
				work = append(work, expr.Input)
			case ir.ChoiceValue:
				choice = true
				work = append(work, expr.Input, expr.Alternative)
			case ir.ValueName:
				if src, ok := loads[site]; ok {
					dst := def.Variable
					neighbors[dst] = append(neighbors[dst], src)
					neighbors[src] = append(neighbors[src], dst)
					if choice {
						site = ir.Span{}
					}
					idx.Copies[def.Span] = site
				}
			}
		}
	}
	for root := range written {
		if idx.Groups[root] != nil {
			continue
		}
		group := &ir.ReceiverGroup{Keys: map[string]bool{}, Aliased: len(neighbors[root]) > 0}
		idx.Groups[root] = group
		queue := []ir.FlowVariable{root}
		for len(queue) > 0 {
			v := queue[0]
			queue = queue[1:]
			if err := g.ChargeFlow(len(written[v]) + len(neighbors[v])); err != nil {
				return err
			}
			for _, w := range written[v] {
				if w.Elements != nil {
					group.Elements = true
				} else {
					group.Keys[w.Name] = true
				}
				group.Captured = group.Captured || w.Captured
			}
			for _, next := range neighbors[v] {
				if idx.Groups[next] == nil {
					idx.Groups[next] = group
					queue = append(queue, next)
				}
			}
		}
	}
	return nil
}

// Follow each copy at its own evaluation point. Rebinding the source
// later cannot change the identity retained by an earlier copy.
func objectOrigin(g *ir.Graph, defs ir.ReachingDefinitions, load ir.Span) (ir.Span, error) {
	for i := 0; i <= len(defs.Members.Copies); i++ {
		if err := g.ChargeFlow(1); err != nil {
			return ir.Span{}, err
		}
		reaching := defs.Uses[load]
		if reaching.MayBeUnbound || len(reaching.Sites) != 1 {
			break
		}
		site := reaching.Sites[0]
		source, copied := defs.Members.Copies[site]
		if !copied {
			return site, nil
		}
		if source.End == 0 {
			break
		}
		load = source
	}
	return ir.Span{}, nil
}
