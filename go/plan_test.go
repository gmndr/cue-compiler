package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuildPlanTrinoTenantOrder(t *testing.T) {
	root := repoRoot(t)
	c, err := NewCompiler(root)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := c.buildPlan("trino-tenant")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Steps) != 6 {
		t.Fatalf("expected 6 steps, got %d: %v", len(plan.Steps), plan.Steps)
	}
	pos := map[string]int{}
	for _, s := range plan.Steps {
		pos[s.Release] = s.Order
		if s.Namespace != "okdp-demo" {
			t.Fatalf("namespace of %s: %s", s.Release, s.Namespace)
		}
	}
	// trino en dernier, après ses prérequis
	last := plan.Steps[len(plan.Steps)-1]
	if last.Release != "trino" {
		t.Fatalf("last step should be trino, got %s", last.Release)
	}
	for _, pre := range []string{"hive", "s3", "pg", "eso", "cnpg-operator"} {
		if pos[pre] >= pos["trino"] {
			t.Fatalf("%s must come before trino (order %d vs %d)", pre, pos[pre], pos["trino"])
		}
	}
	// hive après pg et s3 (ses provisioners)
	if pos["pg"] >= pos["hive"] || pos["s3"] >= pos["hive"] {
		t.Fatalf("pg and s3 must come before hive")
	}
	// pg après cnpg-operator (dépendance de rôle cnpg)
	if pos["cnpg-operator"] >= pos["pg"] {
		t.Fatalf("cnpg-operator must come before pg")
	}
	// la release trino a un values file, les autres non (pas de template)
	for _, s := range plan.Steps {
		if s.Release == "trino" && s.ValuesFile != "go/generated/trino-tenant/helm/trino-values.yaml" {
			t.Fatalf("trino valuesFile: %q", s.ValuesFile)
		}
		if s.Release != "trino" && s.ValuesFile != "" {
			t.Fatalf("%s should have no valuesFile, got %q", s.Release, s.ValuesFile)
		}
	}
}

func TestBuildPlanCycle(t *testing.T) {
	td := t.TempDir()
	copyDir(t, filepath.Join(repoRoot(t), "catalog"), filepath.Join(td, "catalog"))
	// deux services qui dépendent l'un de l'autre via leurs rôles
	svcA := `
apiVersion: okdp.io/v1alpha1
kind: ServiceDefinition
metadata:
  name: svc-a
spec:
  chart: { name: a, version: 0.0.0 }
  roles: [ role-a ]
  dependencies: [ role-b ]
`
	svcB := `
apiVersion: okdp.io/v1alpha1
kind: ServiceDefinition
metadata:
  name: svc-b
spec:
  chart: { name: b, version: 0.0.0 }
  roles: [ role-b ]
  dependencies: [ role-a ]
`
	writeFile(t, filepath.Join(td, "catalog/services/svc-a.yaml"), svcA)
	writeFile(t, filepath.Join(td, "catalog/services/svc-b.yaml"), svcB)
	platform := `
apiVersion: okdp.io/v1alpha1
kind: Platform
metadata:
  name: cyc
spec:
  type: monoNamespace
  namespace: ns
  releases:
    a: { service: svc-a }
    b: { service: svc-b }
`
	writeFile(t, filepath.Join(td, "platforms/cyc.yaml"), platform)
	c, err := NewCompiler(td)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.buildPlan("cyc"); err == nil {
		t.Fatal("expected cycle error")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
