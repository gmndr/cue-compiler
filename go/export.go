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

// emitAll écrit l'arborescence générée complète d'une platform sous outdir :
//
//	<outdir>/                 : contracts.cue, <release>.cue
//	<outdir>/helm/            : <release>-values.yaml, plan.yaml, commands.sh
//	<outdir>/umbrella/        : Chart.yaml, values.yaml, commands.sh
//	<outdir>/argo|flux/       : .gitkeep (réservés ArgoCD / Flux)
//
// cmdPrefix est le chemin relatif (depuis la racine du dépôt) utilisé dans
// les commandes générées, ex. "go/generated/trino-tenant".
// Retourne la map chemin-relatif -> contenu de tous les fichiers écrits
// (pour le mode --check).
func (c *Compiler) emitAll(name string, compiled *Compiled, outdir, cmdPrefix string) (map[string]string, error) {
	if err := c.emitCueFiles(name, compiled, outdir); err != nil {
		return nil, err
	}
	written := map[string]string{}
	record := func(rel, content string) { written[filepath.ToSlash(rel)] = content }

	entries, err := os.ReadDir(outdir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".cue") {
			data, _ := os.ReadFile(filepath.Join(outdir, e.Name()))
			record(e.Name(), string(data))
		}
	}

	helmDir := filepath.Join(outdir, "helm")
	umbDir := filepath.Join(outdir, "umbrella")
	for _, d := range []string{helmDir, umbDir, filepath.Join(outdir, "argo"), filepath.Join(outdir, "flux")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	for _, d := range []string{"argo", "flux"} {
		content := "# réservé (ArgoCD/Flux) — généré par le moteur\n"
		if err := os.WriteFile(filepath.Join(outdir, d, ".gitkeep"), []byte(content), 0o644); err != nil {
			return nil, err
		}
		record(d+"/.gitkeep", content)
	}

	umbrellaValues := map[string]map[string]interface{}{}
	for _, relName := range sortedReleaseNames(compiled) {
		text, err := cueExport(outdir, relName+".values")
		if err != nil {
			return nil, err
		}
		rel := filepath.Join("helm", relName+"-values.yaml")
		if err := os.WriteFile(filepath.Join(outdir, rel), []byte(text), 0o644); err != nil {
			return nil, err
		}
		record(rel, text)
		umbrellaValues[relName] = compiled.Releases[relName].Values
	}

	plan, err := c.buildPlan(name)
	if err != nil {
		return nil, err
	}
	planYAML, err := yaml.Marshal(plan)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(helmDir, "plan.yaml"), planYAML, 0o644); err != nil {
		return nil, err
	}
	record("helm/plan.yaml", string(planYAML))

	var cmds strings.Builder
	cmds.WriteString("#!/bin/sh\n# Plan de déploiement généré — commandes Helm dans l'ordre topologique.\n# Exécuter depuis la racine du dépôt.\nset -e\n")
	for _, step := range plan.Steps {
		cmds.WriteString(step.Command + "\n")
	}
	if err := os.WriteFile(filepath.Join(helmDir, "commands.sh"), []byte(cmds.String()), 0o755); err != nil {
		return nil, err
	}
	record("helm/commands.sh", cmds.String())

	// umbrella/Chart.yaml : une dépendance par release (alias = release).
	deps := []interface{}{}
	for _, step := range plan.Steps {
		repo := step.Chart
		chartName := chartNameOf(step)
		if _, err := os.Stat(filepath.Join(c.Root, "charts", chartName)); err == nil {
			// le chemin file:// est relatif au répertoire logique de
			// l'umbrella (pas au répertoire temporaire du mode --check)
			logicalUmbDir := filepath.Join(c.Root, filepath.FromSlash(cmdPrefix), "umbrella")
			rel, err := filepath.Rel(logicalUmbDir, filepath.Join(c.Root, "charts", chartName))
			if err == nil {
				repo = "file://" + filepath.ToSlash(rel)
			}
		}
		deps = append(deps, map[string]interface{}{
			"name":       chartName,
			"version":    step.Version,
			"repository": repo,
			"alias":      step.Release,
			"condition":  step.Release + ".enabled",
		})
	}
	chartYAML, err := yaml.Marshal(map[string]interface{}{
		"apiVersion":   "v2",
		"name":         "okdp-umbrella-" + name,
		"description":  "Umbrella chart généré pour la platform " + name + " — déploie les releases dans l'ordre des dépendances.",
		"type":         "application",
		"version":      "0.1.0",
		"dependencies": deps,
	})
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(umbDir, "Chart.yaml"), chartYAML, 0o644); err != nil {
		return nil, err
	}
	record("umbrella/Chart.yaml", string(chartYAML))

	// umbrella/values.yaml : values nestées par release + enabled: true.
	uv := map[string]interface{}{}
	for _, step := range plan.Steps {
		entry := map[string]interface{}{"enabled": true}
		if v, ok := umbrellaValues[step.Release]; ok {
			for k, val := range v {
				entry[k] = val
			}
		}
		uv[step.Release] = entry
	}
	uvYAML, err := yaml.Marshal(uv)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(umbDir, "values.yaml"), uvYAML, 0o644); err != nil {
		return nil, err
	}
	record("umbrella/values.yaml", string(uvYAML))

	umbCmds := fmt.Sprintf("#!/bin/sh\n# Déploiement par umbrella chart — exécuter depuis la racine du dépôt.\nset -e\nhelm dependency build %s\nhelm upgrade --install %s %s -n %s -f %s/values.yaml\n",
		cmdPrefix+"/umbrella", name, cmdPrefix+"/umbrella", plan.Namespace, cmdPrefix+"/umbrella")
	if err := os.WriteFile(filepath.Join(umbDir, "commands.sh"), []byte(umbCmds), 0o755); err != nil {
		return nil, err
	}
	record("umbrella/commands.sh", umbCmds)

	return written, nil
}

func sortedReleaseNames(compiled *Compiled) []string {
	names := make([]string, 0, len(compiled.Releases))
	for rn := range compiled.Releases {
		names = append(names, rn)
	}
	sort.Strings(names)
	return names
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
	outdir := filepath.Join(root, filepath.FromSlash(compiler.GenPrefix), name)
	cmdPrefix := compiler.GenPrefix + "/" + name
	if len(compiled.Releases) == 0 {
		fmt.Printf("[skip] %s: aucune release avec un template implémenté (traitées à part: %s)\n",
			name, strings.Join(compiled.Skipped, ", "))
	}
	if check {
		tmp := filepath.Join(root, ".check-"+name)
		os.RemoveAll(tmp)
		if err := os.MkdirAll(tmp, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "[err] %s: %v\n", name, err)
			return 1
		}
		defer os.RemoveAll(tmp)
		expected, err := compiler.emitAll(name, compiled, tmp, cmdPrefix)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[err] %s: %v\n", name, err)
			return 1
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
			fmt.Fprintf(os.Stderr, "[check] %s: %s n'est pas à jour: %s\n",
				name, compiler.GenPrefix, strings.Join(drift, ", "))
			return 1
		}
		fmt.Printf("[check] %s: à jour\n", name)
		return 0
	}
	written, err := compiler.emitAll(name, compiled, outdir, cmdPrefix)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[err] %s: %v\n", name, err)
		return 1
	}
	for _, relName := range sortedReleaseNames(compiled) {
		fmt.Printf("[gen] %s: %s/%s/helm/%s-values.yaml (%s)\n", name, compiler.GenPrefix, name, relName, compiled.Releases[relName].Service)
	}
	fmt.Printf("[gen] %s: %d fichiers sous %s/%s/ (helm, umbrella, argo, flux)\n", name, len(written), compiler.GenPrefix, name)
	for _, relName := range compiled.Skipped {
		fmt.Printf("[skip] %s: release '%s' sans template implémenté (traité à part)\n", name, relName)
	}
	return 0
}
