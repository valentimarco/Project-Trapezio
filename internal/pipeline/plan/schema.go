// The JSON Schema sent to the LLM for structured output, generated from Go
// structs with invopop/jsonschema and post-processed so that every property
// is required and additionalProperties is false (Chat Completions strict
// mode), and so that Target, Parser and Role are enum-restricted to the
// catalog. Sheet-level defaults are deliberately not part of the schema: the
// LLM proposes columns only.
package plan

import (
	"encoding/json"
	"sort"
	"sync"

	"github.com/invopop/jsonschema"
)

// llmColumn mirrors Column for schema generation.
type llmColumn struct {
	Index         int            `json:"index"`
	Header        string         `json:"header"`
	Target        Target         `json:"target"`
	Parser        Parser         `json:"parser"`
	ParserOptions map[string]any `json:"parser_options"`
	Confidence    float64        `json:"confidence"`
	Rationale     string         `json:"rationale"`
}

// llmSheet mirrors Sheet without Defaults.
type llmSheet struct {
	Role           SheetRole   `json:"role"`
	ContinuationOf *string     `json:"continuation_of"`
	HeaderRow      int         `json:"header_row"`
	SkipReason     *string     `json:"skip_reason"`
	Columns        []llmColumn `json:"columns"`
}

var (
	schemaOnce sync.Once
	schema     map[string]any
)

// LLMSchema returns the strict JSON Schema of one sheet's plan, as
// map[string]any ready for llm.Request.Schema — the natural shape of a JSON
// Schema document (dynamic properties, $refs, enums), built once under the
// sync.Once and shared read-only. The result is shared and must
// not be modified by callers.
func LLMSchema() map[string]any {
	schemaOnce.Do(func() {
		reflected := jsonschema.Reflect(&llmSheet{})
		b, err := reflected.MarshalJSON()
		if err != nil {
			panic("plan: marshal generated schema: " + err.Error())
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			panic("plan: unmarshal generated schema: " + err.Error())
		}

		// invopop reflects the root type as a $ref into $defs; hoist the
		// root object so strict-mode servers see a plain object schema.
		// The hoisted definition must be removed, or re-attaching $defs
		// below makes the root reference itself (an unmarshaled cyclic map
		// that any recursive walk would explode on).
		defs, _ := m["$defs"].(map[string]any)
		if root, ok := defs["llmSheet"].(map[string]any); ok {
			m = root
			delete(defs, "llmSheet")
		}

		// invopop inlines named string types; give Target, Parser and Role
		// their own enum-restricted definitions and point the properties at
		// them.
		if defs == nil {
			defs = map[string]any{}
		}
		defs["plan.Target"] = enumDef(targetStrings(AllTargets()))
		defs["plan.Parser"] = enumDef(parserStrings(AllParsers()))
		defs["plan.SheetRole"] = enumDef(roleStrings(AllRoles()))
		if col, ok := defs["llmColumn"].(map[string]any); ok {
			if props, ok := col["properties"].(map[string]any); ok {
				props["target"] = map[string]any{"$ref": "#/$defs/plan.Target"}
				props["parser"] = map[string]any{"$ref": "#/$defs/plan.Parser"}
			}
		}
		if props, ok := m["properties"].(map[string]any); ok {
			props["role"] = map[string]any{"$ref": "#/$defs/plan.SheetRole"}
		}
		m["$defs"] = defs

		strictify(m)
		for _, def := range defs {
			strictify(def)
		}
		schema = m
	})
	return schema
}

// enumDef builds an enum-restricted string definition.
func enumDef(values []any) map[string]any {
	return map[string]any{"type": "string", "enum": values}
}

func targetStrings(ts []Target) []any {
	out := make([]any, len(ts))
	for i, t := range ts {
		out[i] = string(t)
	}
	return out
}

func parserStrings(ps []Parser) []any {
	out := make([]any, len(ps))
	for i, p := range ps {
		out[i] = string(p)
	}
	return out
}

func roleStrings(rs []SheetRole) []any {
	out := make([]any, len(rs))
	for i, r := range rs {
		out[i] = string(r)
	}
	return out
}

// strictify walks a schema node and makes every object strict: all properties
// required, additionalProperties false. An object without properties (the
// free-form parser_options) keeps its shape so any option name is allowed.
func strictify(node any) {
	switch n := node.(type) {
	case map[string]any:
		if n["type"] == "object" {
			if props, ok := n["properties"].(map[string]any); ok {
				required := make([]string, 0, len(props))
				for name := range props {
					required = append(required, name)
				}
				sort.Strings(required)
				req := make([]any, len(required))
				for i, r := range required {
					req[i] = r
				}
				n["required"] = req
				n["additionalProperties"] = false
				for _, prop := range props {
					strictify(prop)
				}
			} else {
				delete(n, "additionalProperties")
			}
		}
		if items, ok := n["items"]; ok {
			strictify(items)
		}
	case []any:
		for _, v := range n {
			strictify(v)
		}
	}
}
