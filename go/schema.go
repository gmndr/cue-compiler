package main

import (
	"fmt"
	"regexp"
	"strings"
)

func validateSchema(value interface{}, schema map[string]interface{}, path string, errors *[]string) {
	t, _ := schema["type"].(string)
	switch t {
	case "object":
		m, ok := value.(map[string]interface{})
		if !ok {
			*errors = append(*errors, path+": attendu un objet")
			return
		}
		props := asMap(schema["properties"])
		for _, r := range asSlice(schema["required"]) {
			key, _ := r.(string)
			if _, ok := m[key]; !ok {
				*errors = append(*errors, fmt.Sprintf("%s: champ requis '%s' absent", path, key))
			}
		}
		if schema["additionalProperties"] == false {
			for k := range m {
				if _, ok := props[k]; !ok {
					*errors = append(*errors, fmt.Sprintf("%s: champ '%s' non autorisé (additionalProperties: false)", path, k))
				}
			}
		}
		for k, v := range m {
			if ps, ok := props[k]; ok {
				validateSchema(v, asMap(ps), path+"."+k, errors)
			}
		}
	case "array":
		s, ok := value.([]interface{})
		if !ok {
			*errors = append(*errors, path+": attendu une liste")
			return
		}
		if items, ok := schema["items"].(map[string]interface{}); ok && items != nil {
			for i, v := range s {
				validateSchema(v, items, fmt.Sprintf("%s[%d]", path, i), errors)
			}
		}
	case "string":
		s, ok := value.(string)
		if !ok {
			*errors = append(*errors, path+": attendu une chaîne")
			return
		}
		if enum := asSlice(schema["enum"]); enum != nil {
			found := false
			for _, e := range enum {
				if e == s {
					found = true
				}
			}
			if !found {
				*errors = append(*errors, fmt.Sprintf("%s: '%s' hors de l'enum %v", path, s, enum))
			}
		}
		if pattern, ok := schema["pattern"].(string); ok && pattern != "" {
			if !regexp.MustCompile(pattern).MatchString(s) {
				*errors = append(*errors, fmt.Sprintf("%s: '%s' ne matche pas %s", path, s, pattern))
			}
		}
	case "integer":
		switch n := value.(type) {
		case int:
			_ = n
		case float64:
			if n != float64(int(n)) {
				*errors = append(*errors, path+": attendu un entier")
			}
		default:
			*errors = append(*errors, path+": attendu un entier")
		}
	case "number":
		switch value.(type) {
		case int, float64:
		default:
			*errors = append(*errors, path+": attendu un nombre")
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			*errors = append(*errors, path+": attendu un booléen")
		}
	}
}

func schemaDefaults(schema map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	for k, ps := range asMap(schema["properties"]) {
		psm := asMap(ps)
		if d, ok := psm["default"]; ok {
			out[k] = d
		} else if psm["type"] == "object" {
			if nested := schemaDefaults(psm); len(nested) > 0 {
				out[k] = nested
			}
		}
	}
	return out
}

func cueType(t string) string {
	switch t {
	case "string":
		return "string"
	case "integer":
		return "int"
	case "number":
		return "number"
	case "boolean":
		return "bool"
	}
	return "_"
}

func jsonString(s string) string {
	var b strings.Builder
	enc := jsonNewEncoder(&b)
	enc.Encode(s)
	return strings.TrimRight(b.String(), "\n")
}

func schemaPropCue(ps map[string]interface{}) string {
	var base string
	if enum := asSlice(ps["enum"]); enum != nil {
		var parts []string
		def, hasDef := ps["default"]
		inEnum := false
		if hasDef {
			for _, e := range enum {
				if e == def {
					inEnum = true
				}
			}
		}
		if hasDef && inEnum {
			for _, e := range enum {
				parts = append(parts, jsonString(fmt.Sprint(e)))
			}
		} else {
			if hasDef {
				parts = append(parts, jsonString(fmt.Sprint(def)))
			}
			for _, e := range enum {
				parts = append(parts, jsonString(fmt.Sprint(e)))
			}
		}
		base = strings.Join(parts, " | ")
	} else {
		switch ps["type"] {
		case "object":
			base = schemaStructCue(ps)
		case "array":
			it := asMap(ps["items"])["type"]
			if it != nil {
				base = "[..." + cueType(fmt.Sprint(it)) + "]"
			} else {
				base = "[...]"
			}
		default:
			base = cueType(fmt.Sprint(ps["type"]))
		}
	}
	if ps["type"] == "string" {
		if pattern, ok := ps["pattern"].(string); ok && pattern != "" {
			base = base + " & =~" + jsonString(pattern)
		}
	}
	if _, hasDef := ps["default"]; hasDef && asSlice(ps["enum"]) == nil {
		base = literal(ps["default"]) + " | (" + base + ")"
	}
	return base
}

func schemaStructCue(schema map[string]interface{}) string {
	props := asMap(schema["properties"])
	required := map[string]bool{}
	for _, r := range asSlice(schema["required"]) {
		if s, ok := r.(string); ok {
			required[s] = true
		}
	}
	lines := []string{"{"}
	for _, name := range sortedKeys(props) {
		opt := "?"
		if required[name] {
			opt = ""
		}
		lines = append(lines, "\t"+fieldKey(name)+opt+": "+schemaPropCue(asMap(props[name])))
	}
	lines = append(lines, "}")
	return strings.Join(lines, "\n")
}
