package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gmndr/cue-compiler/go/templates"
)

func templatesRegistryHas(tplFile string) bool { return templates.Registry[tplFile] != nil }

// PlanStep est une étape du plan de déploiement : une release Helm dans
// l'ordre topologique de ses dépendances.
type PlanStep struct {
	Order      int    `yaml:"order"`
	Release    string `yaml:"release"`
	Service    string `yaml:"service"`
	Chart      string `yaml:"chart"`
	Version    string `yaml:"version"`
	Namespace  string `yaml:"namespace"`
	ValuesFile string `yaml:"valuesFile,omitempty"`
	Command    string `yaml:"command"`
}

// Plan est le plan de déploiement d'une platform : releases ordonnées
// (opérateurs/capacités d'abord, provisioners, puis consommateurs).
type Plan struct {
	Platform  string     `yaml:"platform"`
	Namespace string     `yaml:"namespace,omitempty"`
	Steps     []PlanStep `yaml:"steps"`
}

// buildPlan calcule l'ordre de déploiement des releases d'une platform par
// tri topologique (Kahn, départage alphabétique) sur deux types d'arêtes :
//   - provisioner -> consommateur (connections claim/claimRef de la platform) ;
//   - dépendances de services (spec.dependencies = rôles d'autres services,
//     résolus via spec.roles des ServiceDefinition).
func (c *Compiler) buildPlan(name string) (*Plan, error) {
	platform, err := loadYAML(filepath.Join(c.Root, "platforms", name+".yaml"))
	if err != nil {
		return nil, fail("platform '%s' introuvable (%s)", name, err)
	}
	if platform["kind"] != "Platform" {
		return nil, fail("kind attendu 'Platform'")
	}
	spec := asMap(platform["spec"])
	releases := asMap(spec["releases"])

	roleToReleases := map[string][]string{}
	for relName, rel := range releases {
		svc := c.Services[asMap(rel)["service"].(string)]
		if svc == nil {
			return nil, fail("release '%s': service '%s' absent de catalog/services/", relName, asMap(rel)["service"])
		}
		for _, r := range asSlice(asMap(svc["spec"])["roles"]) {
			if role, ok := r.(string); ok {
				roleToReleases[role] = append(roleToReleases[role], relName)
			}
		}
	}

	before := map[string]map[string]bool{}
	for relName := range releases {
		before[relName] = map[string]bool{}
	}
	for relName, rel := range releases {
		relM := asMap(rel)
		for _, conn := range asMap(relM["connections"]) {
			cm := asMap(conn)
			var claim map[string]interface{}
			switch {
			case cm["claimRef"] != nil:
				ref, _ := cm["claimRef"].(string)
				claim = asMap(asMap(spec["claims"])[ref])
			case cm["claim"] != nil:
				claim = asMap(cm["claim"])
			}
			if p, ok := claim["provisioner"].(string); ok {
				if _, isRelease := releases[p]; isRelease && p != relName {
					before[relName][p] = true
				}
			}
		}
		svc := c.Services[relM["service"].(string)]
		for _, d := range asSlice(asMap(svc["spec"])["dependencies"]) {
			if role, ok := d.(string); ok {
				for _, p := range roleToReleases[role] {
					if p != relName {
						before[relName][p] = true
					}
				}
			}
		}
	}

	// Kahn avec départage alphabétique pour un ordre déterministe.
	remaining := map[string]int{}
	for relName, deps := range before {
		remaining[relName] = len(deps)
	}
	var order []string
	for {
		var ready []string
		for relName, n := range remaining {
			if n == 0 {
				ready = append(ready, relName)
			}
		}
		if len(ready) == 0 {
			if len(order) < len(releases) {
				return nil, fail("platform '%s': cycle de dépendances entre releases", name)
			}
			break
		}
		sort.Strings(ready)
		next := ready[0]
		order = append(order, next)
		delete(remaining, next)
		for relName, deps := range before {
			if deps[next] {
				remaining[relName]--
			}
		}
	}

	ns, _ := spec["namespace"].(string)
	plan := &Plan{Platform: name, Namespace: ns}
	for i, relName := range order {
		rel := asMap(releases[relName])
		svc := c.Services[rel["service"].(string)]
		chart := asMap(asMap(svc["spec"])["chart"])
		repo, _ := chart["repository"].(string)
		chartName, _ := chart["name"].(string)
		version, _ := chart["version"].(string)
		relNs, err := c.releaseNamespace(platform, rel)
		if err != nil {
			return nil, err
		}
		valuesFile := ""
		if tplFile, ok := asMap(asMap(svc["spec"]))["templateFile"].(string); ok && templatesRegistryHas(tplFile) {
			valuesFile = fmt.Sprintf("%s/%s/helm/%s-values.yaml", c.GenPrefix, name, relName)
		}
		cmd := fmt.Sprintf("helm upgrade --install %s %s/%s --version %s -n %s",
			relName, strings.TrimSuffix(repo, "/"), chartName, version, relNs)
		if valuesFile != "" {
			cmd += " -f " + valuesFile
		}
		plan.Steps = append(plan.Steps, PlanStep{
			Order: i + 1, Release: relName, Service: rel["service"].(string),
			Chart: strings.TrimSuffix(repo, "/") + "/" + chartName, Version: version,
			Namespace: relNs, ValuesFile: valuesFile, Command: cmd,
		})
	}
	return plan, nil
}

func chartNameOf(step PlanStep) string {
	parts := strings.Split(step.Chart, "/")
	return parts[len(parts)-1]
}
