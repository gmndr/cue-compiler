package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"gopkg.in/yaml.v3"
)

// cueExport évalue l'expression expr (ex. "trino.values") sur les fichiers
// .cue du répertoire dir, via la bibliothèque CUE embarquée, et rend du YAML.
func cueExport(dir, expr string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	names := []string{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".cue") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	// Tous les fichiers .cue du répertoire forment un seul package CUE :
	// on les évalue dans une même portée (les références #contract_* entre
	// contracts.cue et <release>.cue doivent se résoudre).
	var sb strings.Builder
	for i, n := range names {
		data, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			return "", err
		}
		src := string(data)
		if i > 0 {
			src = strings.Replace(src, "package platform", "", 1)
		}
		sb.WriteString(src)
		sb.WriteString("\n")
	}
	ctx := cuecontext.New()
	v := ctx.CompileString(sb.String(), cue.Filename(names[0]))
	if v.Err() != nil {
		return "", v.Err()
	}
	val := v.LookupPath(cue.ParsePath(expr))
	if val.Err() != nil {
		return "", val.Err()
	}
	if err := val.Validate(cue.Concrete(true)); err != nil {
		return "", fmt.Errorf("validation CUE de %s: %w", expr, err)
	}
	j, err := val.MarshalJSON()
	if err != nil {
		return "", fmt.Errorf("export JSON de %s: %w", expr, err)
	}
	var any interface{}
	if err := json.Unmarshal(j, &any); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(any); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func compileOne(root, name string, check bool) int {
	compiler, err := NewCompiler(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[err] %s: %v\n", name, err)
		return 1
	}
	compiled, err := compiler.compilePlatform(name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[err] %s: %v\n", name, err)
		return 1
	}
	outdir := filepath.Join(root, "generated", name)
	if len(compiled.Releases) == 0 {
		fmt.Printf("[skip] %s: aucune release avec un template implémenté (traitées à part: %s)\n",
			name, strings.Join(compiled.Skipped, ", "))
		return 0
	}
	if check {
		tmp := filepath.Join(root, ".check-"+name)
		os.RemoveAll(tmp)
		if err := os.MkdirAll(tmp, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "[err] %s: %v\n", name, err)
			return 1
		}
		defer os.RemoveAll(tmp)
		if err := compiler.emitCueFiles(name, compiled, tmp); err != nil {
			fmt.Fprintf(os.Stderr, "[err] %s: %v\n", name, err)
			return 1
		}
		expected := map[string]string{}
		entries, _ := os.ReadDir(tmp)
		for _, e := range entries {
			data, _ := os.ReadFile(filepath.Join(tmp, e.Name()))
			expected[e.Name()] = string(data)
		}
		for relName := range compiled.Releases {
			text, err := cueExport(tmp, relName+".values")
			if err != nil {
				fmt.Fprintf(os.Stderr, "[err] %s: %v\n", name, err)
				return 1
			}
			expected[relName+"-values.yaml"] = text
		}
		var drift []string
		for fname, text := range expected {
			cur, err := os.ReadFile(filepath.Join(outdir, fname))
			if err != nil || string(cur) != text {
				drift = append(drift, fname)
			}
		}
		sort.Strings(drift)
		if len(drift) > 0 {
			fmt.Fprintf(os.Stderr, "[check] %s: generated/ n'est pas à jour: %s\n", name, strings.Join(drift, ", "))
			return 1
		}
		fmt.Printf("[check] %s: à jour\n", name)
		return 0
	}
	if err := compiler.emitCueFiles(name, compiled, outdir); err != nil {
		fmt.Fprintf(os.Stderr, "[err] %s: %v\n", name, err)
		return 1
	}
	relNames := make([]string, 0, len(compiled.Releases))
	for rn := range compiled.Releases {
		relNames = append(relNames, rn)
	}
	sort.Strings(relNames)
	for _, relName := range relNames {
		text, err := cueExport(outdir, relName+".values")
		if err != nil {
			fmt.Fprintf(os.Stderr, "[err] %s: %v\n", name, err)
			return 1
		}
		ypath := filepath.Join(outdir, relName+"-values.yaml")
		if err := os.WriteFile(ypath, []byte(text), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "[err] %s: %v\n", name, err)
			return 1
		}
		rel, _ := filepath.Rel(root, ypath)
		fmt.Printf("[gen] %s: %s (%s)\n", name, rel, compiled.Releases[relName].Service)
	}
	for _, relName := range compiled.Skipped {
		fmt.Printf("[skip] %s: release '%s' sans template implémenté (traité à part)\n", name, relName)
	}
	return 0
}
