package syntax

import (
	"strings"
	"sync"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	canopy "m31labs.dev/canopy/pkg/facts"
)

type factProgramKey struct {
	language *gts.Language
	kinds    canopy.FactKind
	name     string
}

type outlineProgramKey struct {
	language *gts.Language
	name     string
	query    string
}

// +why=Compiled programs contain grammar metadata, not snapshot state; share them while keeping each extraction's tree and result slices local.
var factPrograms sync.Map
var outlinePrograms sync.Map

// FactProgram reuses an immutable program for the exact grammar, rule owner and fact kinds.
// The grammar pointer matters: upstream rejects trees from another Language,
// even when the languages have the same name.
func FactProgram(lang *gts.Language, kinds canopy.FactKind, entry grammars.LangEntry) (*canopy.FactProgram, error) {
	key := factProgramKey{lang, kinds, entry.Name}
	if cached, ok := factPrograms.Load(key); ok {
		return cached.(func() (*canopy.FactProgram, error))()
	}
	compile := sync.OnceValues(func() (*canopy.FactProgram, error) {
		entry.Language = func() *gts.Language { return lang }
		return canopy.NewFactProgramWithOptions(lang, kinds,
			canopy.WithDeclarationRules(declarationRules(entry)),
			canopy.WithSignatureRules(signatureRules(entry)),
			canopy.WithCallArgumentRules(canopy.CallArgumentRules(entry)))
	})
	cached, _ := factPrograms.LoadOrStore(key, compile)
	return cached.(func() (*canopy.FactProgram, error))()
}

func outlineProgram(lang *gts.Language, entry grammars.LangEntry) (*gts.Outliner, error) {
	// Owner rules are selected by entry name; extensions can share a grammar
	// while using different rules or queries. Keep all three in the identity.
	key := outlineProgramKey{lang, strings.TrimSpace(entry.Name), entry.TagsQuery}
	if cached, ok := outlinePrograms.Load(key); ok {
		return cached.(func() (*gts.Outliner, error))()
	}
	compile := sync.OnceValues(func() (*gts.Outliner, error) {
		return gts.NewOutliner(lang, entry.TagsQuery,
			gts.WithOutlineOwnerRules(grammars.OutlineOwnerRules(entry)))
	})
	cached, _ := outlinePrograms.LoadOrStore(key, compile)
	return cached.(func() (*gts.Outliner, error))()
}

// Signature rows use the same lexical scope coverage as declaration rows.
func signatureRules(entry grammars.LangEntry) []canopy.SignatureRule {
	rules := canopy.SignatureRules(entry)
	switch entry.Name {
	case "javascript", "typescript", "tsx":
		propertyAdded := false
		for i, rule := range rules {
			if entry.Name != "javascript" && rule.NodeType == "method_definition" {
				rules[i].ModifierNodeTypes = append(rule.ModifierNodeTypes, "get", "set")
			}
			// Canopy restricts this signature to interfaces. Mirror the
			// declaration coverage until object types have an upstream row.
			if rule.NodeType == "method_signature" && len(rule.Ancestors) == 1 && rule.Ancestors[0] == "interface_body" {
				rule.Ancestors = []string{"object_type"}
				rule.ContainerPath = nil
				rules = append(rules, rule)
			}
			if rule.NodeType == "variable_declarator" {
				rule.Ancestors = nil
				rules = append(rules, rule)
				// Reuse Canopy's delegated function shapes and parameter rules.
				// A property gets its name from the key and its signature from the value.
				if !propertyAdded {
					rule.NodeType, rule.Kind = "pair", "property"
					rule.NameField, rule.NameNodeType = "key", "property_identifier"
					rule.ParentChildField, rule.ParentChildNodeType = "", ""
					rules = append(rules, rule)
					propertyAdded = true
				}
			}
		}
	}
	return rules
}
