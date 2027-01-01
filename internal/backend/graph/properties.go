package graph

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/compforge/codegraph/pkg"
	"github.com/qiankunli/GoGraph/cypher/expr"
)

// A scalar lookup and a whole-entity projection share the same property
// definitions. Only whole projections allocate a map.
type properties struct {
	key   string
	value expr.Value
	all   expr.MapValue
}

func (p *properties) wants(key string) bool { return p.all != nil || p.key == key }

func (p *properties) set(key string, v expr.Value) {
	if p.all != nil {
		p.all[key] = v
	} else if p.key == key {
		p.value = v
	}
}

func (p *properties) text(key, v string) {
	if p.wants(key) {
		p.set(key, expr.StringValue(v))
	}
}

func (p *properties) number(key string, v int) {
	if p.wants(key) {
		p.set(key, expr.IntegerValue(v))
	}
}

func (p *properties) list(key string, items []string) {
	if !p.wants(key) {
		return
	}
	values := make(expr.ListValue, len(items))
	for i, v := range items {
		values[i] = expr.StringValue(v)
	}
	p.set(key, values)
}

func (p *properties) span(prefix string, loc *pkg.Location) {
	if loc == nil || (p.all == nil && !strings.HasPrefix(p.key, prefix)) {
		return
	}
	p.number(prefix+"StartByte", loc.StartByte)
	p.number(prefix+"EndByte", loc.EndByte)
	p.number(prefix+"Line", loc.Line)
	p.number(prefix+"Column", loc.Column)
	p.number(prefix+"EndLine", loc.EndLine)
	p.number(prefix+"EndColumn", loc.EndColumn)
}

// +spec=Single-property reads leave unrelated evidence, markers and documentation unencoded.
// +link=component://docs/backend/query.md#属性投影
func (s *queryIndex) NodeProperty(id uint64, key string) (expr.Value, bool) {
	p := properties{key: key}
	s.nodeProperties(id, &p)
	return p.value, p.value != nil
}

func (s *queryIndex) NodeProperties(id uint64) expr.MapValue {
	p := properties{all: make(expr.MapValue)}
	s.nodeProperties(id, &p)
	return p.all
}

func (s *queryIndex) nodeProperties(id uint64, p *properties) {
	g := s.graph
	n := g.nodes[s.nodes[id]]
	p.text("id", n.ID)
	p.text("kind", string(n.Kind))
	p.text("name", n.Name)
	p.text("qualifiedName", n.QualifiedName)
	p.text("language", n.Language)
	p.text("snapshot", g.report.Snapshot)
	p.set("entrypoint", expr.BoolValue(n.Entrypoint))
	if p.wants("level") || p.wants("levelKind") {
		if level, kind := g.levels.nodeKind(n.ID); level != "" {
			p.text("level", level)
			p.text("levelKind", kind)
		}
	}
	if n.Kind.IsOccurrence() {
		p.text("receiver", n.Receiver)
		p.text("referenceKind", string(n.ReferenceKind))
	}
	if r := n.Resource; r != nil {
		p.text("resourcePath", r.Path)
		p.text("resourceExpression", r.Expression)
	}
	if b := n.Binding; b != nil {
		p.text("specifier", b.Specifier)
		p.text("importedName", b.ImportedName)
		p.text("localName", b.LocalName)
		p.text("exportedName", b.ExportedName)
		p.text("form", b.Form)
		p.set("typeOnly", expr.BoolValue(b.TypeOnly))
	}
	if n.Kind == pkg.DocumentNodeKind || n.Kind == pkg.DirectoryNodeKind {
		p.text("path", n.Path)
		if p.wants("tags") {
			tags := make(expr.ListValue, len(n.Tags))
			for i, t := range n.Tags {
				tags[i] = expr.StringValue(t)
			}
			p.set("tags", tags)
		}
	}
	if m := n.Manifest; m != nil {
		p.text("manifestFormat", m.Format)
		p.text("manifestName", m.Name)
		p.text("manifestVersion", m.Version)
		p.set("manifestProject", expr.BoolValue(m.Project))
		p.set("manifestBuildSystem", expr.BoolValue(m.BuildSystem))
		p.set("manifestWorkspace", expr.BoolValue(m.Workspace))
		p.span("manifestName", m.NameLocation)
		p.span("manifestVersion", m.VersionLocation)
	}
	if n.Symlink != "" {
		p.text("symlink", n.Symlink)
	}
	if n.Gitlink != "" {
		p.text("gitlink", n.Gitlink)
	}
	if loc := n.Location; loc != nil {
		p.text("path", loc.Path)
		p.number("line", loc.Line)
		p.number("column", loc.Column)
		p.number("startByte", loc.StartByte)
		p.number("endByte", loc.EndByte)
		p.number("endLine", loc.EndLine)
		p.number("endColumn", loc.EndColumn)
	}
	if n.SignatureLocation != nil {
		p.text("signature", n.Signature)
		p.span("signature", n.SignatureLocation)
	}
	p.span("name", n.NameLocation)
	if p.wants("markers") {
		var kinds []string
		for _, m := range n.Markers {
			if !slices.Contains(kinds, string(m.Kind)) {
				kinds = append(kinds, string(m.Kind))
			}
		}
		p.list("markers", kinds)
	}
	for _, kind := range []pkg.MarkerKind{pkg.Spec, pkg.Case, pkg.Rule, pkg.Link, pkg.Doc} {
		if !p.wants(string(kind)) {
			continue
		}
		values := expr.ListValue{}
		for _, m := range n.Markers {
			if m.Kind == kind {
				values = append(values, expr.StringValue(m.Text))
			}
		}
		p.set(string(kind), values)
	}
	if p.wants("markerData") {
		encoded, _ := json.Marshal(n.Markers)
		p.text("markerData", string(encoded))
	}
	if p.wants("documentation") {
		docs := make(expr.ListValue, len(n.Documentation))
		for i, doc := range n.Documentation {
			docs[i] = expr.StringValue(doc.Text)
		}
		p.set("documentation", docs)
	}
	if p.wants("documentationData") {
		encoded, _ := json.Marshal(n.Documentation)
		p.text("documentationData", string(encoded))
	}
}

func (s *queryIndex) RelationshipProperty(id uint64, key string) (expr.Value, bool) {
	p := properties{key: key}
	s.relationProperties(id, &p)
	return p.value, p.value != nil
}

func (s *queryIndex) RelationshipProperties(id uint64) expr.MapValue {
	p := properties{all: make(expr.MapValue)}
	s.relationProperties(id, &p)
	return p.all
}

func (s *queryIndex) relationProperties(id uint64, p *properties) {
	r := s.relation(id)
	p.text("id", r.ID)
	p.text("kind", string(r.Kind))
	p.text("source", r.Source)
	p.text("target", r.Target)
	p.text("confidence", string(r.Confidence))
	if r.Kind == pkg.DependsOn {
		level, _ := s.graph.levels.nodeKind(r.Source)
		p.text("level", level)
		p.list("sourceRelationIds", r.SourceRelationIDs)
		if p.wants("sourceKinds") {
			var kinds []string
			for _, key := range r.SourceRelationIDs {
				kind := string(s.graph.relations[key].Kind)
				if !slices.Contains(kinds, kind) {
					kinds = append(kinds, kind)
				}
			}
			slices.Sort(kinds)
			p.list("sourceKinds", kinds)
		}
		return
	}
	if p.wants("bases") {
		p.list("bases", evidenceBases(r))
	}
	if p.wants("evidenceData") {
		p.text("evidenceData", evidenceJSON(r))
	}
	p.text("path", r.Location.Path)
	p.number("line", r.Location.Line)
	p.number("column", r.Location.Column)
	p.number("startByte", r.Location.StartByte)
	p.number("endByte", r.Location.EndByte)
	if r.Kind.IsUse() {
		p.set("uses", expr.BoolValue(true))
	}
	if p.wants("level") {
		if level := s.graph.levels.relationLevel(r); level != "" {
			p.text("level", level)
		}
	}
}
