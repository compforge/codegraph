package main

import (
	"fmt"
	"slices"
	"strings"

	cg "github.com/compforge/codegraph"
)

func checkResults(f fixture, graph *cg.Graph) sample {
	var s sample
	seen := map[string]bool{}
	for _, edge := range graph.Relations() {
		if edge.Location.Path != f.docs[0].Path || edge.Kind != cg.Calls && edge.Kind != cg.Reads {
			continue
		}
		n, _ := graph.Node(edge.Target)
		switch n.Name {
		case "Save", "Name", "Call", "Code":
		default:
			continue
		}
		target := fmt.Sprintf("%s %s %s", edge.Kind, n.Location.Path, n.QualifiedName)
		expected := slices.Contains(f.expected, target)
		if !expected || seen[target] {
			s.Unexpected = append(s.Unexpected, target)
		}
		seen[target] = true
		if expected && edge.Confidence != cg.Constrained {
			s.Confidence = append(s.Confidence, fmt.Sprint(target, " ", edge.Confidence))
		}
	}
	for _, want := range f.expected {
		if !seen[want] {
			s.Missing = append(s.Missing, want)
		}
	}
	slices.Sort(s.Unexpected)
	slices.Sort(s.Confidence)
	return s
}

func checkContracts(f fixture, g *cg.Graph) sample {
	return checkEdges(f, g, cg.Implements, "")
}

func checkDispatch(f fixture, g *cg.Graph) sample {
	return checkEdges(f, g, cg.Calls, "")
}

func checkInjection(f fixture, g *cg.Graph) sample {
	return checkEdges(f, g, cg.Calls, f.docs[1].Path)
}

func checkEdges(f fixture, g *cg.Graph, kind cg.RelationKind, injectionPath string) sample {
	return compareEdges(f, g, func(edge cg.Relation) string {
		if edge.Kind != kind || kind == cg.Calls && edge.Location.Path != f.docs[0].Path {
			return ""
		}
		from, _ := g.Node(edge.Source)
		to, _ := g.Node(edge.Target)
		basis := ""
		if len(edge.Evidence) == 1 {
			basis = edge.Evidence[0].Basis
		}
		key := basis + " " + from.QualifiedName + " " + to.QualifiedName
		if injectionPath != "" && edge.Confidence == cg.Speculative {
			if len(edge.Evidence) != 1 || edge.Evidence[0].Location == nil || edge.Evidence[0].Location.Path != injectionPath {
				key += " wrong injection site"
			}
		}
		return key
	})
}

func compareEdges(f fixture, g *cg.Graph, identify func(cg.Relation) string) sample {
	var result sample
	want := map[string]string{}
	for _, w := range f.expected {
		confidence, target, _ := strings.Cut(w, " ")
		want[target] = confidence
	}
	for _, edge := range g.Relations() {
		key := identify(edge)
		if key == "" {
			continue
		}
		if confidence, ok := want[key]; !ok {
			result.Unexpected = append(result.Unexpected, key)
		} else if string(edge.Confidence) != confidence {
			result.Confidence = append(result.Confidence, key+" "+string(edge.Confidence))
		}
		delete(want, key)
	}
	for target := range want {
		result.Missing = append(result.Missing, target)
	}
	slices.Sort(result.Missing)
	slices.Sort(result.Unexpected)
	slices.Sort(result.Confidence)
	return result
}
