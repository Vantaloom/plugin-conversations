package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"vantaloom.dev/sdk/go/acp"
)

// Standard form elicitation (MCP / ACP `requestedSchema`, as Antigravity sends it): the questions come from the
// schema — one per property, in the schema's order, `required` decides which may stay empty — and the answer goes
// back keyed by property with the schema's types: a choice as its `enum` / `const` value, a multi-choice as an array,
// a number as a number, a yes / no as a boolean. Vantaloom's own richer questions (`_meta` vantaloom/questions) keep
// their structured `{answers: [...]}` reply.

// formField is how one schema property's answer goes back.
type formField struct {
	typ    string         // "string" | "number" | "integer" | "boolean" | "array"
	values map[string]any // option label -> the value the agent expects
	// otherKey: the free-text companion property ("<key>_other", Antigravity's convention) that takes this choice
	// question's own typed answer.
	otherKey string
}

type schemaOption struct {
	Const any    `json:"const"`
	Title string `json:"title"`
}

type schemaChoices struct {
	Enum      []any          `json:"enum"`
	EnumNames []string       `json:"enumNames"`
	OneOf     []schemaOption `json:"oneOf"`
	AnyOf     []schemaOption `json:"anyOf"`
}

type schemaProperty struct {
	schemaChoices
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Type        string        `json:"type"`
	Items       schemaChoices `json:"items"`
}

const (
	formYes = "是"
	formNo  = "否"
)

// choices lists a property's options as (label, value) pairs.
func (c schemaChoices) choices() ([]string, []any) {
	var labels []string
	var values []any
	for i, v := range c.Enum {
		label := fmt.Sprint(v)
		if i < len(c.EnumNames) && strings.TrimSpace(c.EnumNames[i]) != "" {
			label = strings.TrimSpace(c.EnumNames[i])
		}
		labels, values = append(labels, label), append(values, v)
	}
	for _, o := range append(append([]schemaOption(nil), c.OneOf...), c.AnyOf...) {
		label := strings.TrimSpace(o.Title)
		if label == "" {
			label = fmt.Sprint(o.Const)
		}
		labels, values = append(labels, label), append(values, o.Const)
	}
	return labels, values
}

// orderedPropertyKeys reads the property names of a `properties` object in document order.
func orderedPropertyKeys(raw json.RawMessage) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.New("properties is not an object")
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		keys = append(keys, key)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

// questionsFromSchema turns a plain requestedSchema into questions plus how each answer goes back.
func questionsFromSchema(p acp.ElicitationCreateParams) ([]askedQuestion, map[string]formField, error) {
	var schema struct {
		Properties map[string]schemaProperty `json:"properties"`
		Required   []string                  `json:"required"`
	}
	var rawProps struct {
		Properties json.RawMessage `json:"properties"`
	}
	if len(p.RequestedSchema) > 0 {
		if err := json.Unmarshal(p.RequestedSchema, &schema); err != nil {
			return nil, nil, fmt.Errorf("requestedSchema: %w", err)
		}
		_ = json.Unmarshal(p.RequestedSchema, &rawProps)
	}
	var keys []string
	if len(rawProps.Properties) > 0 {
		var err error
		if keys, err = orderedPropertyKeys(rawProps.Properties); err != nil {
			return nil, nil, fmt.Errorf("requestedSchema properties: %w", err)
		}
	}
	required := map[string]bool{}
	for _, r := range schema.Required {
		required[r] = true
	}
	var qs []askedQuestion
	fields := map[string]formField{}
	for _, key := range keys {
		prop := schema.Properties[key]
		q := askedQuestion{ID: key, Question: firstNonBlank(prop.Title, prop.Description, key), Optional: !required[key]}
		f := formField{typ: prop.Type, values: map[string]any{}}
		labels, values := prop.choices()
		switch prop.Type {
		case "array":
			q.MultiSelect = true
			labels, values = prop.Items.choices()
		case "boolean":
			labels, values = []string{formYes, formNo}, []any{true, false}
		}
		for i, l := range labels {
			q.Options = append(q.Options, askedOption{Label: l})
			f.values[l] = values[i]
		}
		q.AllowCustom = len(labels) == 0
		qs = append(qs, q)
		fields[key] = f
	}
	qs = foldOtherCompanions(qs, fields)
	if len(qs) == 0 && strings.TrimSpace(p.Message) != "" {
		qs = []askedQuestion{{ID: "answer", Question: strings.TrimSpace(p.Message), AllowCustom: true}}
		fields["answer"] = formField{typ: "string", values: map[string]any{}}
	}
	qs, err := validateQuestions(qs)
	return qs, fields, err
}

// foldOtherCompanions merges a free-text property "<key>_other" into the choice question <key> as its "other
// answer" box (one question on the card instead of two); the typed text still goes back under "<key>_other".
func foldOtherCompanions(qs []askedQuestion, fields map[string]formField) []askedQuestion {
	index := map[string]int{}
	for i, q := range qs {
		index[q.ID] = i
	}
	drop := map[string]bool{}
	for _, q := range qs {
		base, ok := strings.CutSuffix(q.ID, "_other")
		if !ok || len(q.Options) > 0 || fields[q.ID].typ != "string" {
			continue
		}
		bi, ok := index[base]
		if !ok || len(qs[bi].Options) == 0 || qs[bi].MultiSelect {
			continue
		}
		qs[bi].AllowCustom = true
		f := fields[base]
		f.otherKey = q.ID
		fields[base] = f
		drop[q.ID] = true
	}
	out := qs[:0]
	for _, q := range qs {
		if !drop[q.ID] {
			out = append(out, q)
		}
	}
	return out
}

// formContent turns the card's answers into the schema-shaped content the agent asked for.
func formContent(fields map[string]formField, cardAnswers json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Answers []struct {
			ID       string   `json:"id"`
			Selected []string `json:"selected"`
			Custom   string   `json:"custom"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(cardAnswers, &in); err != nil {
		return nil, fmt.Errorf("answers: %w", err)
	}
	out := map[string]any{}
	for _, a := range in.Answers {
		f, ok := fields[a.ID]
		if !ok {
			continue
		}
		custom := strings.TrimSpace(a.Custom)
		switch f.typ {
		case "array":
			var vals []any
			for _, s := range a.Selected {
				if v, ok := f.values[s]; ok {
					vals = append(vals, v)
				}
			}
			if len(vals) > 0 {
				out[a.ID] = vals
			}
		case "integer":
			if custom == "" {
				continue
			}
			n, err := strconv.ParseInt(custom, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("%s: expected an integer", a.ID)
			}
			out[a.ID] = n
		case "number":
			if custom == "" {
				continue
			}
			n, err := strconv.ParseFloat(custom, 64)
			if err != nil {
				return nil, fmt.Errorf("%s: expected a number", a.ID)
			}
			out[a.ID] = n
		default:
			if len(a.Selected) > 0 {
				if v, ok := f.values[a.Selected[0]]; ok {
					out[a.ID] = v
					continue
				}
			}
			if custom == "" {
				continue
			}
			if f.otherKey != "" {
				out[f.otherKey] = custom
			} else {
				out[a.ID] = custom
			}
		}
	}
	b, err := json.Marshal(out)
	return b, err
}
