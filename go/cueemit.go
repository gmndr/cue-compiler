package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func jsonNewEncoder(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc
}

func fieldKey(key string) string {
	if identRe.MatchString(key) && !cueKeywords[key] {
		return key
	}
	return jsonString(key)
}

func literal(v interface{}) string {
	switch t := v.(type) {
	case map[string]interface{}:
		if len(t) == 0 {
			return "{}"
		}
		parts := make([]string, 0, len(t))
		for _, k := range sortedKeys(t) {
			parts = append(parts, fieldKey(k)+": "+literal(t[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case []interface{}:
		if len(t) == 0 {
			return "[]"
		}
		parts := make([]string, 0, len(t))
		for _, item := range t {
			parts = append(parts, literal(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case nil:
		return "null"
	case bool:
		if t {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		if t == math.Trunc(t) && !math.IsInf(t, 0) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'g', -1, 64)
	default:
		return jsonString(fmt.Sprint(t))
	}
}

func emitCueLines(node map[string]interface{}, indent int) []string {
	pad := strings.Repeat("\t", indent)
	lines := []string{}
	for _, k := range sortedKeys(node) {
		key := fieldKey(k)
		if sub, ok := node[k].(map[string]interface{}); ok {
			if len(sub) == 0 {
				lines = append(lines, pad+key+": {}")
			} else {
				lines = append(lines, pad+key+": {")
				lines = append(lines, emitCueLines(sub, indent+1)...)
				lines = append(lines, pad+"}")
			}
		} else {
			lines = append(lines, pad+key+": "+literal(node[k]))
		}
	}
	return lines
}

var cueDefName = regexp.MustCompile(`[^a-zA-Z0-9_]`)

func contractDefName(cname string) string {
	return "#contract_" + cueDefName.ReplaceAllString(cname, "_") + "_binding"
}

// emitCueFiles écrit contracts.cue et <release>.cue dans outdir.
func (c *Compiler) emitCueFiles(name string, compiled *Compiled, outdir string) error {
	if err := os.MkdirAll(outdir, 0o755); err != nil {
		return err
	}
	used := map[string]bool{}
	for _, res := range compiled.Releases {
		for _, conn := range res.Connections {
			used[asMap(conn)["contract"].(string)] = true
		}
	}
	usedNames := make([]string, 0, len(used))
	for cn := range used {
		usedNames = append(usedNames, cn)
	}
	sort.Strings(usedNames)

	contractsLines := []string{
		"// Schémas CUE des contrats utilisés, depuis catalog/contracts/ — généré par le moteur Go (go/).",
		"package platform",
		"",
	}
	for _, cname := range usedNames {
		contract := c.Contracts[cname]
		contractsLines = append(contractsLines, contractDefName(cname)+": "+schemaStructCue(asMap(asMap(contract["spec"])["binding"])))
		contractsLines = append(contractsLines, "")
	}
	if err := os.WriteFile(filepath.Join(outdir, "contracts.cue"), []byte(strings.Join(contractsLines, "\n")), 0o644); err != nil {
		return err
	}

	relNames := make([]string, 0, len(compiled.Releases))
	for rn := range compiled.Releases {
		relNames = append(relNames, rn)
	}
	sort.Strings(relNames)
	for _, relName := range relNames {
		res := compiled.Releases[relName]
		defs := map[string]string{}
		for cn := range used {
			defs[cn] = contractDefName(cn)
		}
		lines := []string{
			fmt.Sprintf("// Bindings résolus et values pour la release '%s' (platform %s) — généré par le moteur Go (go/).", relName, name),
			"package platform",
			"",
			fieldKey(relName) + ": {",
			"\tbindings: {",
		}
		connSlots := make([]string, 0, len(res.Connections))
		for slot := range res.Connections {
			connSlots = append(connSlots, slot)
		}
		sort.Strings(connSlots)
		for _, slot := range connSlots {
			conn := res.Connections[slot]
			d := defs[asMap(conn)["contract"].(string)]
			lines = append(lines, "\t\t"+fieldKey(slot)+": "+d+" & {")
			lines = append(lines, emitCueLines(asMap(conn["binding"]), 3)...)
			lines = append(lines, "\t\t}")
		}
		lines = append(lines, "\t}")
		lines = append(lines, "\tvalues: {")
		lines = append(lines, emitCueLines(res.Values, 2)...)
		lines = append(lines, "\t}")
		lines = append(lines, "}")
		if err := os.WriteFile(filepath.Join(outdir, relName+".cue"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}
