import json
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(REPO_ROOT / "tools"))

import compile_platform as cp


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


class TestCompileTrinoTenant(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.compiler = cp.Compiler(REPO_ROOT)
        cls.compiled = cls.compiler.compile_platform("trino-tenant")

    def test_only_trino_has_template(self):
        self.assertEqual(set(self.compiled["releases"]), {"trino"})
        self.assertIn("s3", self.compiled["skipped"])
        self.assertIn("hive", self.compiled["skipped"])

    def test_bindings_resolved(self):
        conns = self.compiled["releases"]["trino"]["connections"]
        self.assertEqual(conns["catalog"]["contract"], "hive-metastore")
        self.assertEqual(conns["catalog"]["binding"]["thriftUri"],
                         "thrift://hive.okdp-demo.svc.cluster.local:9083")
        self.assertEqual(conns["catalog"]["binding"]["warehouse"], "s3://hive/")
        self.assertEqual(conns["catalogStorage"]["binding"]["endpoint"],
                         "http://s3.okdp-demo.svc.cluster.local:8333")
        self.assertEqual(conns["catalogStorage"]["binding"]["bucket"], "hive")
        acc = conns["catalogStorageAccess"]["binding"]
        self.assertEqual(acc["accessKeyIdSecretRef"],
                         {"name": "okdp-bind-trino-catalogstorageaccess", "key": "access-key-id"})
        self.assertEqual(acc["secretAccessKeySecretRef"],
                         {"name": "okdp-bind-trino-catalogstorageaccess", "key": "secret-access-key"})

    def test_values_minimal(self):
        values = self.compiled["releases"]["trino"]["values"]
        self.assertEqual(set(values), {"server", "additionalConfigProperties", "catalogs", "env"})
        self.assertEqual(values["server"], {"workers": 0})
        self.assertEqual(set(values["catalogs"]), {"hive", "tpch", "tpcds"})
        self.assertIsNone(values["catalogs"]["tpch"])
        self.assertIsNone(values["catalogs"]["tpcds"])

    def test_catalog_properties(self):
        hive = self.compiled["releases"]["trino"]["values"]["catalogs"]["hive"]
        self.assertIn("connector.name=hive", hive)
        self.assertIn("hive.metastore.uri=thrift://hive.okdp-demo.svc.cluster.local:9083", hive)
        self.assertIn("hive.s3.endpoint=http://s3.okdp-demo.svc.cluster.local:8333", hive)
        self.assertIn("hive.s3.path-style-access=true", hive)

    def test_no_cleartext_secret(self):
        values = self.compiled["releases"]["trino"]["values"]
        blob = json.dumps(values)
        self.assertNotIn("CHANGE_ME", blob)
        for entry in values["env"]:
            self.assertIn("valueFrom", entry)
            self.assertIn("secretKeyRef", entry["valueFrom"])
        for line in values["catalogs"]["hive"].splitlines():
            if "aws-access-key" in line or "aws-secret-key" in line:
                self.assertIn("${", line)
        self.assertIn("${TRINO_SHARED_SECRET}", values["additionalConfigProperties"][0])

    def _tmp_root(self, td, platform=None):
        root = Path(td)
        shutil.copytree(REPO_ROOT / "catalog", root / "catalog")
        shutil.copytree(REPO_ROOT / "templates", root / "templates")
        (root / "platforms").mkdir()
        if platform is None:
            shutil.copy(REPO_ROOT / "platforms/trino-tenant.yaml", root / "platforms/trino-tenant.yaml")
        else:
            import yaml as _yaml
            (root / "platforms/trino-tenant.yaml").write_text(_yaml.safe_dump(platform), encoding="utf-8")
        (root / "charts/trino").mkdir(parents=True)
        shutil.copy(REPO_ROOT / "charts/trino/values.yaml", root / "charts/trino/values.yaml")
        return root

    def test_unknown_contract_fails(self):
        platform = cp.load_yaml(REPO_ROOT / "platforms/trino-tenant.yaml")
        platform["spec"]["releases"]["trino"]["connections"]["catalog"]["claim"]["contract"] = "inexistant"
        with tempfile.TemporaryDirectory() as td:
            c = cp.Compiler(self._tmp_root(td, platform))
            with self.assertRaises(cp.CompileError):
                c.compile_platform("trino-tenant")

    def test_claim_value_required_by_contract(self):
        platform = cp.load_yaml(REPO_ROOT / "platforms/trino-tenant.yaml")
        del platform["spec"]["releases"]["trino"]["connections"]["catalogStorageAccess"]["claim"]["values"]["bucket"]
        with tempfile.TemporaryDirectory() as td:
            c = cp.Compiler(self._tmp_root(td, platform))
            with self.assertRaises(cp.CompileError):
                c.compile_platform("trino-tenant")


class TestEmissionAndCheck(unittest.TestCase):
    def test_check_is_clean_after_generation(self):
        rc = cp.compile_one(REPO_ROOT, "trino-tenant", check=True)
        self.assertEqual(rc, 0)

    def test_check_detects_drift(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            for sub in ("catalog", "platforms", "templates", "charts", "tools", "cue.mod"):
                src = REPO_ROOT / sub
                if src.is_dir():
                    shutil.copytree(src, root / sub)
            shutil.copytree(REPO_ROOT / "generated", root / "generated")
            target = root / "generated/trino-tenant/trino-values.yaml"
            target.write_text("tampered: true\n", encoding="utf-8")
            rc = cp.compile_one(root, "trino-tenant", check=True)
            self.assertEqual(rc, 1)

    def test_cue_schemas_emitted(self):
        compiler = cp.Compiler(REPO_ROOT)
        compiled = compiler.compile_platform("trino-tenant")
        with tempfile.TemporaryDirectory() as td:
            outdir = Path(td)
            compiler.emit_cue("trino-tenant", compiled, outdir)
            contracts = (outdir / "contracts.cue").read_text(encoding="utf-8")
            self.assertIn("#contract_hive_metastore_binding", contracts)
            self.assertIn('thriftUri: string =~ "^thrift://"', contracts)
            trino_cue = (outdir / "trino.cue").read_text(encoding="utf-8")
            self.assertIn("catalog: #contract_hive_metastore_binding & {", trino_cue)
            self.assertIn('thriftUri: "thrift://hive.okdp-demo.svc.cluster.local:9083"', trino_cue)
            self.assertIn("values: {", trino_cue)


if __name__ == "__main__":
    unittest.main()
