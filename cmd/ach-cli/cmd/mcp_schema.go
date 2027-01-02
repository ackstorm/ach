// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ackstorm/ach/internal/cli/render"
)

// schemaField is one key of a JSON object, in the order the server sent it.
type schemaField struct {
	key   string
	value json.RawMessage
}

func schemaFields(raw json.RawMessage) ([]schemaField, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return nil, err
	}
	var fields []schemaField
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, err
		}
		field := schemaField{key: fmt.Sprint(key)}
		if err := dec.Decode(&field.value); err != nil {
			return nil, err
		}
		fields = append(fields, field)
	}
	return fields, nil
}

// writeMCPTool prints a tool like kubectl explain: its description, then each
// parameter with its type, its description and the rest of its schema.
func writeMCPTool(out io.Writer, tool *mcp.Tool) error {
	w := new(bytes.Buffer)
	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		return err
	}
	schema, err := schemaFields(raw)
	if err != nil {
		return err
	}
	var params, rest []schemaField
	for _, f := range schema {
		switch f.key {
		case "properties":
			if params, err = schemaFields(f.value); err != nil {
				return err
			}
		case "type", "required", "title", "description", "$schema", "additionalProperties":
		default:
			rest = append(rest, f)
		}
	}
	if description := strings.TrimSpace(tool.Description); description != "" {
		_, _ = fmt.Fprintf(w, "%s\n\n", description)
	}
	if len(params) == 0 {
		_, _ = fmt.Fprintln(w, "No parameters.")
	} else {
		_, _ = fmt.Fprintln(w, "PARAMETERS")
	}
	required := requiredParams(tool)
	optional := func(f schemaField) int {
		if slices.Contains(required, f.key) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(params, func(a, b schemaField) int { return optional(a) - optional(b) })
	for _, p := range params {
		fields, err := schemaFields(p.value)
		if err != nil {
			return err
		}
		if fields, err = dropNullable(fields); err != nil {
			return err
		}
		line, description := "  "+p.key, ""
		fields = slices.DeleteFunc(fields, func(f schemaField) bool {
			switch f.key {
			case "type":
				line += " <" + strings.ReplaceAll(schemaValue(f.value), ", ", "|") + ">"
			case "description":
				description = strings.TrimSpace(schemaValue(f.value))
			default:
				return false
			}
			return true
		})
		if optional(p) == 0 {
			line += " -required-"
		}
		_, _ = fmt.Fprintln(w, line)
		if description != "" {
			_, _ = fmt.Fprintln(w, "    "+strings.ReplaceAll(description, "\n", "\n    "))
		}
		writeConstraints(w, "    ", fields)
	}
	if len(rest) > 0 {
		_, _ = fmt.Fprintln(w)
		writeConstraints(w, "", rest)
	}
	_, err = io.WriteString(out, render.Plain(w.String()))
	return err
}

// writeConstraints prints scalar keywords on one line and each nested one on its own.
func writeConstraints(w io.Writer, indent string, fields []schemaField) {
	var scalars, nested []string
	for _, f := range fields {
		text := f.key + ": " + schemaValue(f.value)
		if f.value[0] == '{' || f.value[0] == '[' {
			nested = append(nested, text)
		} else {
			scalars = append(scalars, text)
		}
	}
	if len(scalars) > 0 {
		nested = append([]string{strings.Join(scalars, ", ")}, nested...)
	}
	for _, text := range nested {
		_, _ = fmt.Fprintln(w, indent+text)
	}
}

// dropNullable reads "anyOf: [X, null]", how servers mark an optional
// parameter, as X. Keys beside anyOf win over the same keys in X.
func dropNullable(fields []schemaField) ([]schemaField, error) {
	i := slices.IndexFunc(fields, func(f schemaField) bool { return f.key == "anyOf" })
	if i < 0 {
		return fields, nil
	}
	var variants []json.RawMessage
	if err := json.Unmarshal(fields[i].value, &variants); err != nil {
		return nil, err
	}
	isNull := func(v json.RawMessage) bool {
		var schema struct{ Type any }
		return json.Unmarshal(v, &schema) == nil && schema.Type == "null"
	}
	kept := slices.DeleteFunc(slices.Clone(variants), isNull)
	if len(variants) != 2 || len(kept) != 1 {
		return fields, nil
	}
	inner, err := schemaFields(kept[0])
	if err != nil {
		return nil, err
	}
	outer := slices.DeleteFunc(slices.Delete(slices.Clone(fields), i, i+1), func(f schemaField) bool {
		return string(f.value) == "null"
	})
	inner = slices.DeleteFunc(inner, func(f schemaField) bool {
		return slices.ContainsFunc(outer, func(o schemaField) bool { return o.key == f.key })
	})
	return append(inner, outer...), nil
}

// schemaValue prints a string bare, a list of scalars separated by commas and
// anything else as compact JSON.
func schemaValue(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) == nil &&
		!slices.ContainsFunc(items, func(i json.RawMessage) bool { return i[0] == '{' || i[0] == '[' }) {
		values := make([]string, len(items))
		for i, item := range items {
			values[i] = schemaValue(item)
		}
		return strings.Join(values, ", ")
	}
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return string(raw)
	}
	return compact.String()
}
