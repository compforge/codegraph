package syntax

import "sort"

// +spec=Only strict syntax containment establishes declaration ownership; shared ranges remain siblings and lexical visibility is bound separately.
func AssignDeclarationParents(decls []Declaration, language string) {
	sort.SliceStable(decls, func(i, j int) bool {
		a, b := decls[i], decls[j]
		if a.Start != b.Start {
			return a.Start < b.Start
		}
		if a.End != b.End {
			return a.End > b.End
		}
		return a.NameSpan.Start < b.NameSpan.Start
	})
	var stack []int
	for i := range decls {
		d := &decls[i]
		d.Parent, d.QualifiedName = -1, d.Name
		for len(stack) > 0 {
			p := decls[stack[len(stack)-1]]
			if p.Start <= d.Start && p.End >= d.End && p.End-p.Start > d.End-d.Start {
				break
			}
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			d.Parent = stack[len(stack)-1]
			d.QualifiedName = decls[d.Parent].QualifiedName + "." + d.Name
			if d.Kind == "function" && decls[d.Parent].Kind == "class" {
				d.Kind = "method"
			}
		} else if d.Receiver != "" {
			d.QualifiedName = d.Receiver + "." + d.Name
		}
		if d.Container != "" {
			for j := 0; j < i; j++ {
				p := decls[j]
				container := p.Name
				if p.Container != "" {
					container = p.Container + "." + p.Name
				}
				if p.Span == d.ContainerSpan && container == d.Container && p.Start <= d.Start && p.End >= d.End && p.End-p.Start > d.End-d.Start {
					d.Parent = j
					d.QualifiedName = p.QualifiedName + "." + d.Name
					break
				}
			}
		}
		if language == "go" && (d.Kind == "field" || d.Kind == "variable" || d.Kind == "constant") {
			continue
		}
		stack = append(stack, i)
	}
}
