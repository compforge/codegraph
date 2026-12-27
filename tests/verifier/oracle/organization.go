package oracle

import (
	"encoding/json"
	"sort"

	cg "github.com/compforge/codegraph"
)

func RelationKey(r Relation) string { b, _ := json.Marshal(r); return string(b) }

// Complete source contribution/member edges from oracle-owned spans. Receiver
// and initializer ownership come from the language SDKs. Other nesting uses AST
// declaration containment. Neither production facts nor graph IDs are inputs.
func CompleteOrganizations(o *Snapshot) {
	if o.Organizations == nil {
		return
	}
	roots := map[string]string{}
	for id, u := range o.Organizations {
		for path, at := range u.Contributions {
			roots[path] = id
			o.Relations = append(o.Relations, Relation{"file:" + path, id, cg.Declares, at}, Relation{"file:" + path, id, cg.InNamespace, at})
			if u.Parent != "" {
				o.Relations = append(o.Relations, Relation{u.Parent, id, cg.Contains, at})
			}
		}
	}
	for key, d := range o.Declarations {
		// +spec=Object keys have independently known declaration ranges,
		// even when only selected keys are published. They own no namespace.
		// +link=component://docs/verifier/corpus.md#依赖覆盖
		if d.Supported || d.Reason == "object_property" {
			o.Relations = append(o.Relations, Relation{"file:" + d.Span.Path, key, cg.Declares, d.Span})
		}
		if !d.Supported {
			continue
		}
		owner := roots[d.Span.Path]
		size := int(^uint(0) >> 1)
		if explicit := o.Owners[key]; explicit != "" {
			owner = explicit
		} else {
			for parent, p := range o.Declarations {
				if parent != key && p.Supported && p.Kind != cg.Field && p.Span.Path == d.Span.Path && p.Span.Start <= d.Span.Start && p.Span.End >= d.Span.End && p.Span.End-p.Span.Start < size {
					owner = parent
					size = p.Span.End - p.Span.Start
				}
			}
		}
		if owner != "" {
			o.Relations = append(o.Relations, Relation{owner, key, cg.Contains, d.Span})
		}
	}
	for _, i := range o.Imports {
		if _, ok := o.Organizations[i.Target]; i.Class == "internal" && ok {
			o.Relations = append(o.Relations, Relation{"file:" + i.Site.Path, i.Target, cg.Imports, i.Site})
		}
	}
	// Independent occurrence oracle also keeps references and calls at the same
	// source/target as distinct kinds, and repeated calls as distinct locations.
	for kind, uses := range map[cg.RelationKind]map[string]Occurrence{cg.Calls: o.Calls, cg.References: o.References} {
		for _, u := range uses {
			if u.Class != "internal" {
				continue
			}
			source := "file:" + u.Site.Path
			size := int(^uint(0) >> 1)
			for k, d := range o.Declarations {
				// A TypeScript property can own a reference inside its written type
				// even though full property declarations are scored outside the contract.
				ownsUse := d.Supported || d.Kind == cg.Property && d.Reason == "property"
				if ownsUse && d.Span.Path == u.Site.Path && d.Span.Start <= u.Site.Start && d.Span.End >= u.Site.End && d.Span.End-d.Span.Start < size {
					source = k
					size = d.Span.End - d.Span.Start
				}
			}
			o.Relations = append(o.Relations, Relation{source, u.Target, kind, u.Site})
		}
	}
	sort.Slice(o.Relations, func(i, j int) bool { return RelationKey(o.Relations[i]) < RelationKey(o.Relations[j]) })
}
