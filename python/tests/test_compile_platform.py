import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import yaml

REPO_ROOT = Path(__file__).resolve().parent.parent.parent
sys.path.insert(0, str(REPO_ROOT / "python" / "tools"))

import compile_platform as cp

FIXTURE_SERVICE = """
apiVersion: okdp.io/v1alpha1
kind: ServiceDefinition
metadata:
  name: fixture
spec:
  chart: { name: fixture, version: 0.0.0 }
  templateFile: fixture
"""

FIXTURE_PLATFORM = """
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
"""

FIXTURE_TEMPLATE = '''def render(ctx):
    storage = ctx["connections"]["storage"]["binding"]
    return {
        "server": {"workers": ctx["parameters"]["workers"]},
        "storage": {"endpoint": storage["endpoint"], "bucket": storage["bucket"]},
    }
'''


def make_fixture_root(td: str) -> Path:
    root = Path(td)
    shutil.copytree(REPO_ROOT / "catalog", root / "catalog")
    (root / "catalog/services/fixture.yaml").write_text(FIXTURE_SERVICE, encoding="utf-8")
    (root / "platforms").mkdir()
    (root / "platforms/fixture.yaml").write_text(FIXTURE_PLATFORM, encoding="utf-8")
    (root / "python/templates").mkdir(parents=True)
    (root / "python/templates/fixture.py").write_text(FIXTURE_TEMPLATE, encoding="utf-8")
    return root


class TestBindingSecretName(unittest.TestCase):
    def test_dns1123(self):
        self.assertEqual(cp.binding_secret_name("trino", "catalogStorageAccess"),
                         "okdp-bind-trino-catalogstorageaccess")


class TestSchemaValidation(unittest.TestCase):
    def test_required_missing(self):
        contract = cp.load_yaml(REPO_ROOT / "catalog/contracts/s3-bucket.yaml")
        errors = []
        cp.validate_schema({"endpoint": "http://x"}, contract["spec"]["binding"], "b", errors)
        self.assertTrue(any("bucket" in e for e in errors))

    def test_additional_properties_rejected(self):
        contract = cp.load_yaml(REPO_ROOT / "catalog/contracts/s3-access.yaml")
        errors = []
        cp.validate_schema({"bucket": "hive", "access": "readwrite",
                            "accessKeyIdSecretRef": {"name": "s", "key": "k"},
                            "secretAccessKeySecretRef": {"name": "s", "key": "k"},
                            "inconnu": 1}, contract["spec"]["binding"], "b", errors)
        self.assertTrue(any("inconnu" in e for e in errors))

    def test_enum_and_pattern(self):
        contract = cp.load_yaml(REPO_ROOT / "catalog/contracts/s3-access.yaml")
        errors = []
        cp.validate_schema({"bucket": "Bad_Bucket"}, contract["spec"]["claim"], "c", errors)
        self.assertTrue(errors)

    def test_schema_struct_cue(self):
        contract = cp.load_yaml(REPO_ROOT / "catalog/contracts/hive-metastore.yaml")
        cue = cp.schema_struct_cue(contract["spec"]["binding"])
        self.assertIn("warehouse: string", cue)
        self.assertIn('thriftUri: string & =~"^thrift://"', cue)


class TestResolveConnection(unittest.TestCase):
    def setUp(self):
        self.compiler = cp.Compiler(REPO_ROOT)
        self.platform = cp.load_yaml(REPO_ROOT / "platforms/trino-tenant.yaml")
        self.trino = self.platform["spec"]["releases"]["trino"]

    def resolve(self, slot):
        return self.compiler.resolve_connection(self.platform, "trino", slot, self.trino["connections"][slot])

    def test_hive_metastore_binding(self):
        conn = self.resolve("catalog")
        self.assertEqual(conn["contract"], "hive-metastore")
        self.assertEqual(conn["provisioner"], "hive")
        self.assertEqual(conn["binding"]["thriftUri"], "thrift://hive.okdp-demo.svc.cluster.local:9083")
        self.assertEqual(conn["binding"]["warehouse"], "s3://hive/")

    def test_s3_bucket_binding(self):
        conn = self.resolve("catalogStorage")
        self.assertEqual(conn["contract"], "s3-bucket")
        self.assertEqual(conn["binding"]["endpoint"], "http://s3.okdp-demo.svc.cluster.local:8333")
        self.assertEqual(conn["binding"]["bucket"], "hive")
        self.assertEqual(conn["binding"]["pathStyle"], True)

    def test_s3_access_binding_secret_refs_only(self):
        conn = self.resolve("catalogStorageAccess")
        b = conn["binding"]
        self.assertEqual(b["accessKeyIdSecretRef"],
                         {"name": "okdp-bind-trino-catalogstorageaccess", "key": "access-key-id"})
        self.assertEqual(b["secretAccessKeySecretRef"],
                         {"name": "okdp-bind-trino-catalogstorageaccess", "key": "secret-access-key"})

    def test_unknown_contract_fails(self):
        self.trino["connections"]["catalog"]["claim"]["contract"] = "inexistant"
        with self.assertRaises(cp.CompileError):
            self.resolve("catalog")

    def test_claim_value_required_by_contract(self):
        del self.trino["connections"]["catalogStorageAccess"]["claim"]["values"]["bucket"]
        with self.assertRaises(cp.CompileError):
            self.resolve("catalogStorageAccess")

    def test_unknown_claim_ref_fails(self):
        with self.assertRaises(cp.CompileError):
            self.compiler.resolve_connection(self.platform, "trino", "x", {"claimRef": "inexistant"})


class TestCueRequired(unittest.TestCase):
    def test_missing_cue_binary_fails(self):
        with mock.patch.object(cp.shutil, "which", return_value=None):
            with self.assertRaises(cp.CompileError) as ctx:
                cp.find_cue()
            self.assertIn("cue", str(ctx.exception))

    def test_too_old_cue_version_fails(self):
        with mock.patch.object(cp.shutil, "which", return_value="/fake/cue"), \
             mock.patch.object(cp.subprocess, "run",
                               return_value=subprocess.CompletedProcess([], 0, "cue version v0.8.0\n", "")):
            with self.assertRaises(cp.CompileError) as ctx:
                cp.find_cue()
            self.assertIn("v0.9", str(ctx.exception))

    def test_compile_one_requires_cue(self):
        with tempfile.TemporaryDirectory() as td:
            root = make_fixture_root(td)
            with mock.patch.object(cp.shutil, "which", return_value=None):
                with self.assertRaises(cp.CompileError):
                    cp.compile_one(root, "fixture", check=False)


class TestEngineEndToEnd(unittest.TestCase):
    def _compile_with_fake_cue(self, root, name, check):
        fake_export = lambda cue_bin, cwd, cue_dir_rel, rel_name: "# fake cue export\nserver:\n  workers: 3\n"
        with mock.patch.object(cp, "find_cue", return_value="/fake/cue"), \
             mock.patch.object(cp, "run_cue_export", side_effect=fake_export):
            return cp.compile_one(root, name, check=check)

    def test_compile_platform_values_without_cue(self):
        with tempfile.TemporaryDirectory() as td:
            root = make_fixture_root(td)
            compiled = cp.Compiler(root).compile_platform("fixture")
            values = compiled["releases"]["app"]["values"]
            self.assertEqual(values["server"]["workers"], 3)
            self.assertEqual(values["storage"]["endpoint"], "http://s3.test-ns.svc.cluster.local:8333")
            self.assertEqual(values["storage"]["bucket"], "data")

    def test_compile_check_and_drift_with_fixture(self):
        with tempfile.TemporaryDirectory() as td:
            root = make_fixture_root(td)
            rc = self._compile_with_fake_cue(root, "fixture", check=False)
            self.assertEqual(rc, 0)
            outdir = root / "python/generated/fixture"
            values = cp.load_yaml(outdir / "helm" / "app-values.yaml")
            self.assertEqual(values["server"]["workers"], 3)
            contracts = (outdir / "contracts.cue").read_text(encoding="utf-8")
            self.assertIn("#contract_s3_bucket_binding", contracts)
            app_cue = (outdir / "app.cue").read_text(encoding="utf-8")
            self.assertIn("storage: #contract_s3_bucket_binding & {", app_cue)
            self.assertEqual(self._compile_with_fake_cue(root, "fixture", check=True), 0)
            (outdir / "helm" / "app-values.yaml").write_text("tampered: true\n", encoding="utf-8")
            self.assertEqual(self._compile_with_fake_cue(root, "fixture", check=True), 1)

    def test_platform_without_template_is_skipped(self):
        with tempfile.TemporaryDirectory() as td:
            root = make_fixture_root(td)
            (root / "platforms/fixture.yaml").write_text(FIXTURE_PLATFORM.replace(
                "      service: fixture\n", "      service: seaweedfs\n"), encoding="utf-8")
            rc = self._compile_with_fake_cue(root, "fixture", check=False)
            self.assertEqual(rc, 0)
            outdir = root / "python/generated/fixture"
            self.assertFalse(list(outdir.glob("helm/*-values.yaml")))
            self.assertTrue((outdir / "helm/plan.yaml").is_file())


if __name__ == "__main__":
    unittest.main()
