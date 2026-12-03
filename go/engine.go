package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/gmndr/cue-compiler/go/templates"
)

var (
	dns1123Re = regexp.MustCompile(`[^a-z0-9-]+`)
	identRe   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
)

var cueKeywords = map[string]bool{
	"if": true, "for": true, "let": true, "in": true,
	"import": true, "package": true, "else": true,
}

type CompileError struct{ msg string }

func (e *CompileError) Error() string { return e.msg }

func fail(format string, args ...interface{}) error {
	return &CompileError{msg: fmt.Sprintf(format, args...)}
}

func dns1123(s string) string {
	return strings.Trim(dns1123Re.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

func bindingSecretName(consumerRelease, slot string) string {
	return dns1123(fmt.Sprintf("okdp-bind-%s-%s", consumerRelease, slot))
}

func loadYAML(path string) (map[string]interface{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc map[string]interface{}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	return doc, nil
}

func loadDir(root, subdir, kind string) (map[string]map[string]interface{}, error) {
	out := map[string]map[string]interface{}{}
	entries, err := os.ReadDir(filepath.Join(root, subdir))
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		doc, err := loadYAML(filepath.Join(root, subdir, e.Name()))
		if err != nil {
			return nil, err
		}
		if doc != nil && doc["kind"] == kind {
			name, _ := doc["metadata"].(map[string]interface{})["name"].(string)
			out[name] = doc
		}
	}
	return out, nil
}

func asMap(v interface{}) map[string]interface{} {
	if m, ok := v.(map[string]interface{}); ok {
		return m
	}
	return map[string]interface{}{}
}

func asSlice(v interface{}) []interface{} {
	if s, ok := v.([]interface{}); ok {
		return s
	}
	return nil
}

func sortedKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Compiler lit le catalog/ et compile les platforms/ en <GenPrefix>/.
type Compiler struct {
	Root         string
	GenPrefix    string // arborescence de sortie du moteur : "go/generated"
	Services     map[string]map[string]interface{}
	Contracts    map[string]map[string]interface{}
	Provisioners map[string]map[string]interface{}
}

func NewCompiler(root string) (*Compiler, error) {
	services, err := loadDir(root, "catalog/services", "ServiceDefinition")
	if err != nil {
		return nil, err
	}
	contracts, err := loadDir(root, "catalog/contracts", "Contract")
	if err != nil {
		return nil, err
	}
	provisioners, err := loadDir(root, "catalog/provisioners", "ProvisionerSet")
	if err != nil {
		return nil, err
	}
	return &Compiler{Root: root, GenPrefix: "go/generated", Services: services, Contracts: contracts, Provisioners: provisioners}, nil
}

func (c *Compiler) releaseNamespace(platform map[string]interface{}, release map[string]interface{}) (string, error) {
	spec := asMap(platform["spec"])
	if spec["type"] == "monoNamespace" {
		ns, _ := spec["namespace"].(string)
		if ns == "" {
			return "", fail("spec.type=monoNamespace sans spec.namespace")
		}
		return ns, nil
	}
	ns, _ := release["namespace"].(string)
	if ns == "" {
		ns, _ = spec["namespace"].(string)
	}
	if ns == "" {
		return "", fail("release sans namespace (spec.type=multiNamespace sans spec.namespace)")
	}
	return ns, nil
}

func (c *Compiler) resolveConnection(platform map[string]interface{}, consumerRelease, slot string, conn map[string]interface{}, depth int) (map[string]interface{}, error) {
	if depth > 8 {
		return nil, fail("%s.%s: résolution cyclique (claim/provisioner en boucle)", consumerRelease, slot)
	}
	spec := asMap(platform["spec"])

	var claim map[string]interface{}
	switch {
	case conn["claimRef"] != nil:
		ref, _ := conn["claimRef"].(string)
		claims := asMap(spec["claims"])
		cl, ok := claims[ref]
		if !ok {
			return nil, fail("%s.%s: claimRef '%s' inconnu", consumerRelease, slot, ref)
		}
		claim = asMap(cl)
	case conn["claim"] != nil:
		claim = asMap(conn["claim"])
	case conn["connectionRef"] != nil:
		ref, _ := conn["connectionRef"].(string)
		conns := asMap(spec["connections"])
		cc, ok := conns[ref]
		if !ok {
			return nil, fail("%s.%s: connectionRef '%s' inconnu", consumerRelease, slot, ref)
		}
		contractName, _ := asMap(cc)["contract"].(string)
		contract, ok := c.Contracts[contractName]
		if !ok {
			return nil, fail("contrat '%s' absent de catalog/contracts/", contractName)
		}
		binding := map[string]interface{}{}
		for k, v := range schemaDefaults(asMap(asMap(contract["spec"])["binding"])) {
			binding[k] = v
		}
		for k, v := range asMap(asMap(cc)["properties"]) {
			binding[k] = v
		}
		var errors []string
		validateSchema(binding, asMap(asMap(contract["spec"])["binding"]), consumerRelease+"."+slot, &errors)
		if len(errors) > 0 {
			return nil, fail(strings.Join(errors, "; "))
		}
		return map[string]interface{}{"contract": contractName, "provisioner": nil, "binding": binding}, nil
	default:
		return nil, fail("%s.%s: connexion sans claim/claimRef/connectionRef", consumerRelease, slot)
	}

	contractName, _ := claim["contract"].(string)
	contract, ok := c.Contracts[contractName]
	if !ok {
		return nil, fail("contrat '%s' absent de catalog/contracts/", contractName)
	}
	claimValues := asMap(claim["values"])
	var errors []string
	validateSchema(claimValues, asMap(asMap(contract["spec"])["claim"]), consumerRelease+"."+slot+".claim.values", &errors)
	if len(errors) > 0 {
		return nil, fail(strings.Join(errors, "; "))
	}

	provName, _ := claim["provisioner"].(string)
	releases := asMap(spec["releases"])
	provRel, ok := releases[provName]
	if !ok {
		return nil, fail("%s.%s: provisioner '%s' sans release dans la platform", consumerRelease, slot, provName)
	}
	provRelM := asMap(provRel)
	provServiceName, _ := provRelM["service"].(string)
	svc, ok := c.Services[provServiceName]
	if !ok {
		return nil, fail("service '%s' absent de catalog/services/", provServiceName)
	}
	svcProvisioners := asMap(asMap(svc["spec"])["provisioners"])
	pset := c.Provisioners[contractName]
	var providers []string
	for _, p := range asSlice(asMap(asMap(pset["spec"])["provisioners"])) {
		if s, ok := asMap(p)["provider"].(string); ok {
			providers = append(providers, s)
		}
	}
	if _, isProv := svcProvisioners[contractName]; !isProv {
		found := false
		for _, p := range providers {
			if p == "service/"+provServiceName {
				found = true
			}
		}
		if !found {
			return nil, fail("%s.%s: le service '%s' n'est pas provisioner du contrat '%s'", consumerRelease, slot, provServiceName, contractName)
		}
	}
	binding, err := c.computeBinding(platform, contract, provName, provRelM, provServiceName, consumerRelease, slot, claimValues, depth)
	if err != nil {
		return nil, err
	}
	errors = nil
	validateSchema(binding, asMap(asMap(contract["spec"])["binding"]), consumerRelease+"."+slot+".binding", &errors)
	if len(errors) > 0 {
		return nil, fail(strings.Join(errors, "; "))
	}
	secret := asMap(asMap(contract["spec"])["secret"])
	secretRefs := map[string]interface{}{}
	if secret["required"] != nil {
		sname := bindingSecretName(consumerRelease, slot)
		for _, k := range asSlice(secret["required"]) {
			key, _ := k.(string)
			secretRefs[key] = map[string]interface{}{"name": sname, "key": key}
		}
	}
	return map[string]interface{}{
		"contract": contractName, "provisioner": provName, "binding": binding, "secretRefs": secretRefs,
	}, nil
}

func (c *Compiler) computeBinding(platform map[string]interface{}, contract map[string]interface{}, provName string, provRel map[string]interface{}, provServiceName, consumerRelease, slot string, claimValues map[string]interface{}, depth int) (map[string]interface{}, error) {
	contractName, _ := asMap(contract["metadata"])["name"].(string)
	binding := schemaDefaults(asMap(asMap(contract["spec"])["binding"]))
	ns, err := c.releaseNamespace(platform, provRel)
	if err != nil {
		return nil, err
	}
	fqdn := fmt.Sprintf("%s.%s.svc.cluster.local", dns1123(provName), dns1123(ns))
	switch {
	case contractName == "s3-bucket" && provServiceName == "seaweedfs":
		binding["endpoint"] = "http://" + fqdn + ":8333"
	case contractName == "s3-access" && provServiceName == "seaweedfs":
		sname := bindingSecretName(consumerRelease, slot)
		binding["accessKeyIdSecretRef"] = map[string]interface{}{"name": sname, "key": "access-key-id"}
		binding["secretAccessKeySecretRef"] = map[string]interface{}{"name": sname, "key": "secret-access-key"}
	case contractName == "hive-metastore" && provServiceName == "hive-metastore":
		binding["thriftUri"] = "thrift://" + fqdn + ":9083"
		wh, ok := asMap(provRel["connections"])["warehouse"]
		if !ok {
			return nil, fail("provisioner '%s': connexion 'warehouse' requise pour le contrat hive-metastore", provName)
		}
		wconn, err := c.resolveConnection(platform, provName, "warehouse", asMap(wh), depth+1)
		if err != nil {
			return nil, err
		}
		wb := asMap(wconn["binding"])
		prefix, _ := wb["prefix"].(string)
		binding["warehouse"] = fmt.Sprintf("s3://%s/%s", wb["bucket"], prefix)
	case contractName == "postgresql-database" && provServiceName == "postgresql-cnpg":
		binding["host"] = fmt.Sprintf("%s-rw.%s.svc.cluster.local", dns1123(provName), dns1123(ns))
		binding["port"] = 5432
	}
	for k, v := range claimValues {
		binding[k] = v
	}
	return binding, nil
}

// ReleaseResult est le résultat compilé d'une release.
type ReleaseResult struct {
	Service      string
	TemplateFile string
	Connections  map[string]map[string]interface{}
	Values       map[string]interface{}
}

type Compiled struct {
	Platform map[string]interface{}
	Releases map[string]*ReleaseResult
	Skipped  []string
}

func (c *Compiler) compilePlatform(name string) (*Compiled, error) {
	ppath := filepath.Join(c.Root, "platforms", name+".yaml")
	platform, err := loadYAML(ppath)
	if err != nil {
		return nil, fail("platform '%s' introuvable (%s)", name, ppath)
	}
	if platform["kind"] != "Platform" {
		return nil, fail("%s: kind attendu 'Platform'", ppath)
	}
	results := map[string]*ReleaseResult{}
	var skipped []string
	spec := asMap(platform["spec"])
	for _, relName := range sortedKeys(asMap(spec["releases"])) {
		rel := asMap(asMap(spec["releases"])[relName])
		service := c.Services[asMap(rel)["service"].(string)]
		if service == nil {
			return nil, fail("release '%s': service '%s' absent de catalog/services/", relName, asMap(rel)["service"])
		}
		tplFile, _ := asMap(service["spec"])["templateFile"].(string)
		tpl := templates.Registry[tplFile]
		if tplFile == "" || tpl == nil {
			skipped = append(skipped, relName)
			continue
		}
		connections := map[string]map[string]interface{}{}
		for _, slot := range sortedKeys(asMap(rel["connections"])) {
			conn, err := c.resolveConnection(platform, relName, slot, asMap(asMap(rel["connections"])[slot]), 0)
			if err != nil {
				return nil, err
			}
			connections[slot] = conn
		}
		chart := asMap(asMap(service["spec"])["chart"])
		chartDefaults := map[string]interface{}{}
		cvals := filepath.Join(c.Root, "charts", fmt.Sprint(chart["name"]), "values.yaml")
		if data, err := os.ReadFile(cvals); err == nil {
			var d map[string]interface{}
			if yaml.Unmarshal(data, &d) == nil {
				chartDefaults = d
			}
		}
		ns, err := c.releaseNamespace(platform, rel)
		if err != nil {
			return nil, err
		}
		ctx := &templates.Context{
			Platform: name, Release: relName, Namespace: ns,
			Service:     asMap(rel)["service"].(string),
			Parameters:  asMap(rel["parameters"]),
			Connections: connections, Chart: chart, ChartDefaults: chartDefaults,
			BindingSecretName: bindingSecretName,
		}
		values, err := tpl(ctx)
		if err != nil {
			return nil, err
		}
		results[relName] = &ReleaseResult{
			Service: asMap(rel)["service"].(string), TemplateFile: tplFile,
			Connections: connections, Values: values,
		}
	}
	return &Compiled{Platform: platform, Releases: results, Skipped: skipped}, nil
}
