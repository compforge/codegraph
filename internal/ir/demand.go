package ir

import "maps"

// DemandKind orders the coverage required of a document by one query.
type DemandKind uint8

const (
	NoDemand DemandKind = iota
	NamedExports
	AllExports
	DependencyClosure
)

// Demand names exports in the target module, before local aliases.
// Only NamedExports carries names. DependencyClosure survives every hop.
// +link=component://docs/ir/README.md#导入完整性
type Demand struct {
	Kind  DemandKind
	Names map[string]bool
}

// Merge reports a strict increase. Incoming names may belong to another
// import or document, so the receiver must own its own set.
func (d *Demand) Merge(other Demand) bool {
	if other.Kind > d.Kind {
		*d = Demand{Kind: other.Kind, Names: maps.Clone(other.Names)}
		return true
	}
	if d.Kind != NamedExports || other.Kind != NamedExports {
		return false
	}
	before := len(d.Names)
	maps.Copy(d.Names, other.Names)
	return len(d.Names) != before
}

// Demand borrows the current request's requirements, even before admission.
func (g *Graph) Demand(path string) Demand { return g.demands[path] }

// Require joins independent paths on the source graph. Reusable document
// facts and published results never carry request-specific demand.
func (g *Graph) Require(path string, incoming Demand) bool {
	current := g.demands[path]
	if !current.Merge(incoming) {
		return false
	}
	if g.demands == nil {
		g.demands = make(map[string]Demand)
	}
	g.demands[path] = current
	return true
}

// ImportDemand follows the original import ordinals of one document.
type ImportDemand []Demand

func (d ImportDemand) Includes(ordinal int) bool { return d[ordinal].Kind != NoDemand }

// DemandImports applies the same coverage to every static import candidate.
func (f Facts) DemandImports(kind DemandKind) ImportDemand {
	imports := make(ImportDemand, len(f.Imports))
	for i := range imports {
		imports[i].Kind = kind
	}
	return imports
}
