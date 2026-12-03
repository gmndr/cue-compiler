package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/gmndr/cue-compiler/go/templates"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), ".."))
}

func TestBindingSecretName(t *testing.T) {
	if got := bindingSecretName("trino", "catalogStorageAccess"); got != "okdp-bind-trino-catalogstorageaccess" {
		t.Fatalf("got %q", got)
	}
}

func TestSchemaValidation(t *testing.T) {
	root := repoRoot(t)
	contract, err := loadYAML(filepath.Join(root, "catalog/contracts/s3-bucket.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	binding := asMap(asMap(contract["spec"])["binding"])
	var errors []string
	validateSchema(map[string]interface{}{"endpoint": "http://x"}, binding, "b", &errors)
	found := false
	for _, e := range errors {
		if strings.Contains(e, "bucket") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected missing required 'bucket', got %v", errors)
	}

	access, err := loadYAML(filepath.Join(root, "catalog/contracts/s3-access.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	errors = nil
	validateSchema(map[string]interface{}{
		"bucket": "hive", "access": "readwrite",
		"accessKeyIdSecretRef":     map[string]interface{}{"name": "s", "key": "k"},
		"secretAccessKeySecretRef": map[string]interface{}{"name": "s", "key": "k"},
		"inconnu":                  1,
	}, asMap(asMap(access["spec"])["binding"]), "b", &errors)
	found = false
	for _, e := range errors {
		if strings.Contains(e, "inconnu") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected additionalProperties rejection, got %v", errors)
	}

	errors = nil
	validateSchema(map[string]interface{}{"bucket": "Bad_Bucket"}, asMap(asMap(access["spec"])["claim"]), "c", &errors)
	if len(errors) == 0 {
		t.Fatal("expected pattern error for Bad_Bucket")
	}
}

func TestResolveConnection(t *testing.T) {
	root := repoRoot(t)
	c, err := NewCompiler(root)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := loadYAML(filepath.Join(root, "platforms/trino-tenant.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	trino := asMap(asMap(asMap(platform["spec"])["releases"])["trino"])

	conn, err := c.resolveConnection(platform, "trino", "catalog", asMap(asMap(trino["connections"])["catalog"]), 0)
	if err != nil {
		t.Fatal(err)
	}
	if conn["contract"] != "hive-metastore" || conn["provisioner"] != "hive" {
		t.Fatalf("unexpected contract/provisioner: %v / %v", conn["contract"], conn["provisioner"])
	}
	b := asMap(conn["binding"])
	if b["thriftUri"] != "thrift://hive.okdp-demo.svc.cluster.local:9083" {
		t.Fatalf("thriftUri: %v", b["thriftUri"])
	}
	if b["warehouse"] != "s3://hive/" {
		t.Fatalf("warehouse: %v", b["warehouse"])
	}

	conn, err = c.resolveConnection(platform, "trino", "catalogStorage", asMap(asMap(trino["connections"])["catalogStorage"]), 0)
	if err != nil {
		t.Fatal(err)
	}
	b = asMap(conn["binding"])
	if b["endpoint"] != "http://s3.okdp-demo.svc.cluster.local:8333" || b["bucket"] != "hive" || b["pathStyle"] != true {
		t.Fatalf("s3-bucket binding: %v", b)
	}

	conn, err = c.resolveConnection(platform, "trino", "catalogStorageAccess", asMap(asMap(trino["connections"])["catalogStorageAccess"]), 0)
	if err != nil {
		t.Fatal(err)
	}
	b = asMap(conn["binding"])
	ak := asMap(b["accessKeyIdSecretRef"])
	if ak["name"] != "okdp-bind-trino-catalogstorageaccess" || ak["key"] != "access-key-id" {
		t.Fatalf("accessKeyIdSecretRef: %v", ak)
	}

	bad := asMap(asMap(trino["connections"])["catalog"])
	asMap(asMap(bad["claim"]))["contract"] = "inexistant"
	if _, err := c.resolveConnection(platform, "trino", "catalog", bad, 0); err == nil {
		t.Fatal("expected error for unknown contract")
	}
}

const fixtureService = `
apiVersion: okdp.io/v1alpha1
kind: ServiceDefinition
metadata:
  name: fixture
spec:
  chart: { name: fixture, version: 0.0.0 }
  templateFile: fixture
`

const fixturePlatform = `
apiVersion: okdp.io/v1alpha1
kind: Platform
metadata:
  name: fixture
spec:
  type: monoNamespace
  namespace: test-ns
  claims:
    data-bucket: { contract: s3-bucket, provisioner: s3, values: { bucket: data } }
  releases:
    s3: { service: seaweedfs }
    app:
      service: fixture
      parameters: { workers: 3 }
      connections:
        storage: { claimRef: data-bucket }
`

func fixtureTemplate(ctx *templates.Context) (map[string]interface{}, error) {
	storage := asMap(ctx.Connections["storage"]["binding"])
	return map[string]interface{}{
		"server":  map[string]interface{}{"workers": ctx.Parameters["workers"]},
		"storage": map[string]interface{}{"endpoint": storage["endpoint"], "bucket": storage["bucket"]},
	}, nil
}

func makeFixtureRoot(t *testing.T) string {
	t.Helper()
	root := repoRoot(t)
	td := t.TempDir()
	copyDir(t, filepath.Join(root, "catalog"), filepath.Join(td, "catalog"))
	if err := os.WriteFile(filepath.Join(td, "catalog/services/fixture.yaml"), []byte(fixtureService), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(td, "platforms"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(td, "platforms/fixture.yaml"), []byte(fixturePlatform), 0o644); err != nil {
		t.Fatal(err)
	}
	templates.Registry["fixture"] = fixtureTemplate
	t.Cleanup(func() { delete(templates.Registry, "fixture") })
	return td
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dst, e.Name())
		if e.IsDir() {
			copyDir(t, s, d)
			continue
		}
		data, err := os.ReadFile(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(d, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEngineEndToEndFixture(t *testing.T) {
	td := makeFixtureRoot(t)
	if rc := compileOne(td, "fixture", false); rc != 0 {
		t.Fatalf("compile rc=%d", rc)
	}
	outdir := filepath.Join(td, "go/generated/fixture")
	data, err := os.ReadFile(filepath.Join(outdir, "helm", "app-values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]interface{}
	if err := yaml.Unmarshal(data, &values); err != nil {
		t.Fatal(err)
	}
	server := asMap(values["server"])
	if server["workers"] != 3 {
		t.Fatalf("workers: %v", server["workers"])
	}
	storage := asMap(values["storage"])
	if storage["endpoint"] != "http://s3.test-ns.svc.cluster.local:8333" || storage["bucket"] != "data" {
		t.Fatalf("storage: %v", storage)
	}
	contracts, err := os.ReadFile(filepath.Join(outdir, "contracts.cue"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contracts), "#contract_s3_bucket_binding") {
		t.Fatalf("contracts.cue missing s3-bucket def:\n%s", contracts)
	}
	appCue, err := os.ReadFile(filepath.Join(outdir, "app.cue"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(appCue), "storage: #contract_s3_bucket_binding & {") {
		t.Fatalf("app.cue missing unified binding:\n%s", appCue)
	}

	if rc := compileOne(td, "fixture", true); rc != 0 {
		t.Fatalf("check rc=%d, expected 0", rc)
	}
	if err := os.WriteFile(filepath.Join(outdir, "helm", "app-values.yaml"), []byte("tampered: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc := compileOne(td, "fixture", true); rc != 1 {
		t.Fatalf("check after tamper rc=%d, expected 1", rc)
	}
}

func TestTrinoTemplateEndToEnd(t *testing.T) {
	root := repoRoot(t)
	td := t.TempDir()
	copyDir(t, filepath.Join(root, "catalog"), filepath.Join(td, "catalog"))
	copyDir(t, filepath.Join(root, "platforms"), filepath.Join(td, "platforms"))
	copyDir(t, filepath.Join(root, "charts"), filepath.Join(td, "charts"))

	if rc := compileOne(td, "trino-tenant", false); rc != 0 {
		t.Fatalf("compile trino-tenant rc=%d", rc)
	}
	data, err := os.ReadFile(filepath.Join(td, "go/generated/trino-tenant/helm/trino-values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]interface{}
	if err := yaml.Unmarshal(data, &values); err != nil {
		t.Fatal(err)
	}
	server := asMap(values["server"])
	if server["workers"] != 0 {
		t.Fatalf("workers: %v", server["workers"])
	}
	catalogs := asMap(values["catalogs"])
	hive, ok := catalogs["hive"].(string)
	if !ok {
		t.Fatalf("catalog hive missing: %v", catalogs)
	}
	for _, want := range []string{
		"connector.name=hive",
		"hive.metastore.uri=thrift://hive.okdp-demo.svc.cluster.local:9083",
		"hive.s3.endpoint=http://s3.okdp-demo.svc.cluster.local:8333",
		"hive.s3.aws-access-key=${AWS_ACCESS_KEY_ID}",
	} {
		if !strings.Contains(hive, want) {
			t.Fatalf("hive catalog missing %q:\n%s", want, hive)
		}
	}
	if catalogs["tpch"] != nil || catalogs["tpcds"] != nil {
		t.Fatalf("chart-default catalogs should be nulled: %v", catalogs)
	}
	env := asSlice(values["env"])
	names := map[string]bool{}
	for _, e := range env {
		names[asMap(e)["name"].(string)] = true
	}
	for _, want := range []string{"TRINO_SHARED_SECRET", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"} {
		if !names[want] {
			t.Fatalf("env missing %s: %v", want, names)
		}
	}
	if rc := compileOne(td, "trino-tenant", true); rc != 0 {
		t.Fatalf("check rc=%d, expected 0", rc)
	}
}
