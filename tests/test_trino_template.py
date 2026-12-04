import json
import sys
import unittest
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(REPO_ROOT / "tools"))

import compile_platform as cp


class TestTrinoTemplate(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.compiler = cp.Compiler(REPO_ROOT)
        cls.compiled = cls.compiler.compile_platform("trino-tenant")
        cls.values = cls.compiled["releases"]["trino"]["values"]

    def test_only_trino_has_template(self):
        self.assertEqual(set(self.compiled["releases"]), {"trino"})
        self.assertIn("s3", self.compiled["skipped"])
        self.assertIn("hive", self.compiled["skipped"])

    def test_values_minimal(self):
        values = self.values
        self.assertEqual(set(values), {"server", "additionalConfigProperties", "catalogs", "env"})
        self.assertEqual(values["server"], {"workers": 0})
        self.assertEqual(set(values["catalogs"]), {"hive", "tpch", "tpcds"})
        self.assertIsNone(values["catalogs"]["tpch"])
        self.assertIsNone(values["catalogs"]["tpcds"])

    def test_hive_catalog_properties(self):
        hive = self.values["catalogs"]["hive"]
        self.assertIn("connector.name=hive", hive)
        self.assertIn("hive.metastore.uri=thrift://hive.okdp-demo.svc.cluster.local:9083", hive)
        self.assertIn("hive.s3.endpoint=http://s3.okdp-demo.svc.cluster.local:8333", hive)
        self.assertIn("hive.s3.path-style-access=true", hive)

    def test_no_cleartext_secret(self):
        blob = json.dumps(self.values)
        self.assertNotIn("CHANGE_ME", blob)
        for entry in self.values["env"]:
            self.assertIn("valueFrom", entry)
            self.assertIn("secretKeyRef", entry["valueFrom"])
        self.assertEqual(
            {e["name"]: e["valueFrom"]["secretKeyRef"] for e in self.values["env"]},
            {
                "TRINO_SHARED_SECRET": {"name": "okdp-bind-trino-internal", "key": "shared-secret"},
                "AWS_ACCESS_KEY_ID": {"name": "okdp-bind-trino-catalogstorageaccess", "key": "access-key-id"},
                "AWS_SECRET_ACCESS_KEY": {"name": "okdp-bind-trino-catalogstorageaccess", "key": "secret-access-key"},
            },
        )
        for line in self.values["catalogs"]["hive"].splitlines():
            if "aws-access-key" in line or "aws-secret-key" in line:
                self.assertIn("${", line)
        self.assertIn("${TRINO_SHARED_SECRET}", self.values["additionalConfigProperties"][0])

    def test_generated_files_up_to_date(self):
        self.assertEqual(cp.compile_one(REPO_ROOT, "trino-tenant", check=True), 0)


if __name__ == "__main__":
    unittest.main()
