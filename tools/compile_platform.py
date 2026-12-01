#!/usr/bin/env python3
"""Compile une Platform (platforms/*.yaml) en fichiers values Helm minimaux, via le catalog/.

Pour chaque release d'une platform dont le service a un template implémenté
(templates/<spec.templateFile>.py, ex. trino), le compilateur :
  1. lit la platform et le catalog (services, contracts, provisioners) ;
  2. résout chaque connection (claim / claimRef / connectionRef) en un binding
     conforme au contrat, en calculant les valeurs fournies par le provisioner
     (endpoints, thriftUri, références de Secrets — jamais de données en clair) ;
  3. fait produire les values du chart par le template du service ;
  4. écrit sous generated/<platform>/ :
       - <release>.cue      : bindings validés contre les schémas CUE des contrats + values
       - contracts.cue      : schémas CUE des contrats utilisés (depuis catalog/contracts/*.yaml)
       - <release>-values.yaml : values Helm (export CUE si le binaire `cue` est disponible,
         sinon sérialisation YAML identique depuis le même modèle)

Usage :
    python3 tools/compile_platform.py [--root DIR] [--check] [platform ...]

    platform : nom de fichier platforms/<platform>.yaml (défaut : toutes les platforms)
    --check  : recompile et échoue si generated/ n'est pas à jour (aucune écriture)
"""

import argparse
import importlib.util
import json
import re
import shutil
import subprocess
import sys
from pathlib import Path

import yaml

REPO_ROOT = Path(__file__).resolve().parent.parent
DNS1123 = re.compile(r"[^a-z0-9-]+")
IDENT = re.compile(r"^[a-zA-Z_][a-zA-Z0-9_]*$")
CUE_KEYWORDS = {"if", "for", "let", "in", "import", "package", "else"}


def field_key(key) -> str:
    key = str(key)
    if IDENT.match(key) and key not in CUE_KEYWORDS:
        return key
    return json.dumps(key, ensure_ascii=False)


def literal(v) -> str:
    if isinstance(v, dict):
        if not v:
            return "{}"
        inner = ", ".join(f"{field_key(k)}: {literal(val)}" for k, val in v.items())
        return "{" + inner + "}"
    if isinstance(v, list):
        if not v:
            return "[]"
        return "[" + ", ".join(literal(item) for item in v) + "]"
    if v is None:
        return "null"
    if isinstance(v, bool):
        return "true" if v else "false"
    if isinstance(v, (int, float)):
        return repr(v)
    return json.dumps(str(v), ensure_ascii=False)


def dns1123(s: str) -> str:
    return DNS1123.sub("-", str(s).lower()).strip("-")


def binding_secret_name(consumer_release: str, slot: str) -> str:
    return dns1123(f"okdp-bind-{consumer_release}-{slot}")


def load_yaml(path: Path):
    with open(path, encoding="utf-8") as f:
        return yaml.safe_load(f)


class _Dumper(yaml.SafeDumper):
    pass


def _str_representer(dumper, data):
    style = "|" if "\n" in data else None
    return dumper.represent_scalar("tag:yaml.org,2002:str", data, style=style)


_Dumper.add_representer(str, _str_representer)


def dump_yaml(values: dict) -> str:
    return yaml.dump(values, Dumper=_Dumper, sort_keys=False, default_flow_style=False, allow_unicode=True, width=120)


def load_dir(root: Path, subdir: str, kind: str) -> dict:
    out = {}
    d = root / subdir
    if not d.is_dir():
        return out
    for p in sorted(d.glob("*.yaml")):
        doc = load_yaml(p)
        if doc and doc.get("kind") == kind:
            out[doc["metadata"]["name"]] = doc
    return out


def validate_schema(value, schema: dict, path: str, errors: list) -> None:
    t = schema.get("type")
    if t == "object":
        if not isinstance(value, dict):
            errors.append(f"{path}: attendu un objet")
            return
        props = schema.get("properties", {})
        for r in schema.get("required", []):
            if r not in value:
                errors.append(f"{path}: champ requis '{r}' absent")
        if schema.get("additionalProperties") is False:
            for k in value:
                if k not in props:
                    errors.append(f"{path}: champ '{k}' non autorisé (additionalProperties: false)")
        for k, v in value.items():
            if k in props:
                validate_schema(v, props[k], f"{path}.{k}", errors)
    elif t == "array":
        if not isinstance(value, list):
            errors.append(f"{path}: attendu une liste")
            return
        items = schema.get("items")
        if items:
            for i, v in enumerate(value):
                validate_schema(v, items, f"{path}[{i}]", errors)
    elif t == "string":
        if not isinstance(value, str):
            errors.append(f"{path}: attendu une chaîne")
            return
        if "enum" in schema and value not in schema["enum"]:
            errors.append(f"{path}: '{value}' hors de l'enum {schema['enum']}")
        if "pattern" in schema and not re.search(schema["pattern"], value):
            errors.append(f"{path}: '{value}' ne matche pas {schema['pattern']}")
    elif t == "integer":
        if not isinstance(value, int) or isinstance(value, bool):
            errors.append(f"{path}: attendu un entier")
    elif t == "number":
        if not isinstance(value, (int, float)) or isinstance(value, bool):
            errors.append(f"{path}: attendu un nombre")
    elif t == "boolean":
        if not isinstance(value, bool):
            errors.append(f"{path}: attendu un booléen")


def schema_defaults(schema: dict) -> dict:
    out = {}
    for k, ps in schema.get("properties", {}).items():
        if "default" in ps:
            out[k] = ps["default"]
        elif ps.get("type") == "object":
            nested = schema_defaults(ps)
            if nested:
                out[k] = nested
    return out


def cue_type(t) -> str:
    return {"string": "string", "integer": "int", "number": "number", "boolean": "bool"}.get(t, "_")


def schema_prop_cue(ps: dict) -> str:
    if "enum" in ps:
        if ps.get("default") in ps["enum"]:
            base = " | ".join(json.dumps(e) for e in ps["enum"])
        else:
            base = " | ".join([json.dumps(ps["default"])] + [json.dumps(e) for e in ps["enum"]])
    elif ps.get("type") == "object":
        base = schema_struct_cue(ps)
    elif ps.get("type") == "array":
        it = ps.get("items", {}).get("type")
        base = f"[...{cue_type(it)}]" if it else "[...]"
    else:
        base = cue_type(ps.get("type"))
    if ps.get("type") == "string" and "pattern" in ps:
        base = f"{base} =~ {json.dumps(ps['pattern'])}"
    if "default" in ps and "enum" not in ps:
        base = f"{literal(ps['default'])} | ({base})"
    return base


def schema_struct_cue(schema: dict) -> str:
    props = schema.get("properties", {})
    req = set(schema.get("required", []))
    lines = ["{"]
    for name, ps in props.items():
        opt = "" if name in req else "?"
        lines.append(f"\t{field_key(name)}{opt}: {schema_prop_cue(ps)}")
    lines.append("}")
    return "\n".join(lines)


def emit_cue(node: dict, indent: int = 0) -> list:
    pad = "\t" * indent
    lines = []
    for k, v in node.items():
        key = field_key(k)
        if isinstance(v, dict):
            if not v:
                lines.append(f"{pad}{key}: {{}}")
            else:
                lines.append(f"{pad}{key}: {{")
                lines += emit_cue(v, indent + 1)
                lines.append(f"{pad}}}")
        else:
            lines.append(f"{pad}{key}: {literal(v)}")
    return lines


class CompileError(Exception):
    pass


class Compiler:
    def __init__(self, root: Path = REPO_ROOT):
        self.root = root
        self.services = load_dir(root, "catalog/services", "ServiceDefinition")
        self.contracts = load_dir(root, "catalog/contracts", "Contract")
        self.provisioners = load_dir(root, "catalog/provisioners", "ProvisionerSet")
        self.templates_dir = root / "templates"

    def release_namespace(self, platform: dict, release: dict) -> str:
        spec = platform["spec"]
        if spec.get("type") == "monoNamespace":
            ns = spec.get("namespace")
            if not ns:
                raise CompileError("spec.type=monoNamespace sans spec.namespace")
            return ns
        ns = release.get("namespace") or spec.get("namespace")
        if not ns:
            raise CompileError("release sans namespace (spec.type=multiNamespace sans spec.namespace)")
        return ns

    def resolve_connection(self, platform: dict, consumer_release: str, slot: str, conn: dict, depth: int = 0) -> dict:
        if depth > 8:
            raise CompileError(f"{consumer_release}.{slot}: résolution cyclique (claim/provisioner en boucle)")
        spec = platform["spec"]
        if "claimRef" in conn:
            claims = spec.get("claims", {})
            if conn["claimRef"] not in claims:
                raise CompileError(f"{consumer_release}.{slot}: claimRef '{conn['claimRef']}' inconnu")
            claim = claims[conn["claimRef"]]
        elif "claim" in conn:
            claim = conn["claim"]
        elif "connectionRef" in conn:
            conns = spec.get("connections", {})
            if conn["connectionRef"] not in conns:
                raise CompileError(f"{consumer_release}.{slot}: connectionRef '{conn['connectionRef']}' inconnu")
            c = conns[conn["connectionRef"]]
            contract_name = c["contract"]
            contract = self.contracts.get(contract_name)
            if not contract:
                raise CompileError(f"contrat '{contract_name}' absent de catalog/contracts/")
            binding = {**schema_defaults(contract["spec"]["binding"]), **c.get("properties", {})}
            errors = []
            validate_schema(binding, contract["spec"]["binding"], f"{consumer_release}.{slot}", errors)
            if errors:
                raise CompileError("; ".join(errors))
            return {"contract": contract_name, "provisioner": None, "binding": binding}
        else:
            raise CompileError(f"{consumer_release}.{slot}: connexion sans claim/claimRef/connectionRef")

        contract_name = claim.get("contract")
        contract = self.contracts.get(contract_name)
        if not contract:
            raise CompileError(f"{consumer_release}.{slot}: contrat '{contract_name}' absent de catalog/contracts/")
        claim_values = claim.get("values", {})
        errors = []
        validate_schema(claim_values, contract["spec"].get("claim", {}), f"{consumer_release}.{slot}.claim.values", errors)
        if errors:
            raise CompileError("; ".join(errors))

        prov_name = claim.get("provisioner")
        releases = spec.get("releases", {})
        if prov_name not in releases:
            raise CompileError(f"{consumer_release}.{slot}: provisioner '{prov_name}' sans release dans la platform")
        prov_rel = releases[prov_name]
        prov_service_name = prov_rel.get("service")
        if prov_service_name not in self.services:
            raise CompileError(f"service '{prov_service_name}' absent de catalog/services/")
        svc_provisioners = set(self.services[prov_service_name].get("spec", {}).get("provisioners", {}))
        pset = self.provisioners.get(contract_name)
        providers = [p.get("provider") for p in (pset or {}).get("spec", {}).get("provisioners", [])]
        if contract_name not in svc_provisioners and f"service/{prov_service_name}" not in providers:
            raise CompileError(
                f"{consumer_release}.{slot}: le service '{prov_service_name}' n'est pas provisioner du contrat '{contract_name}'"
            )
        binding = self.compute_binding(platform, contract, prov_name, prov_rel, prov_service_name, consumer_release, slot, claim_values, depth)
        errors = []
        validate_schema(binding, contract["spec"]["binding"], f"{consumer_release}.{slot}.binding", errors)
        if errors:
            raise CompileError("; ".join(errors))
        secret = contract["spec"].get("secret", {})
        secret_refs = {}
        if secret.get("required"):
            sname = binding_secret_name(consumer_release, slot)
            for key in secret["required"]:
                secret_refs[key] = {"name": sname, "key": key}
        return {"contract": contract_name, "provisioner": prov_name, "binding": binding, "secretRefs": secret_refs}

    def compute_binding(self, platform, contract, prov_name, prov_rel, prov_service_name,
                        consumer_release, slot, claim_values, depth) -> dict:
        contract_name = contract["metadata"]["name"]
        binding = schema_defaults(contract["spec"]["binding"])
        ns = self.release_namespace(platform, prov_rel)
        fqdn = f"{dns1123(prov_name)}.{dns1123(ns)}.svc.cluster.local"
        if contract_name == "s3-bucket" and prov_service_name == "seaweedfs":
            binding["endpoint"] = f"http://{fqdn}:8333"
        elif contract_name == "s3-access" and prov_service_name == "seaweedfs":
            sname = binding_secret_name(consumer_release, slot)
            binding["accessKeyIdSecretRef"] = {"name": sname, "key": "access-key-id"}
            binding["secretAccessKeySecretRef"] = {"name": sname, "key": "secret-access-key"}
        elif contract_name == "hive-metastore" and prov_service_name == "hive-metastore":
            binding["thriftUri"] = f"thrift://{fqdn}:9083"
            wh = prov_rel.get("connections", {}).get("warehouse")
            if not wh:
                raise CompileError(f"provisioner '{prov_name}': connexion 'warehouse' requise pour le contrat hive-metastore")
            wconn = self.resolve_connection(platform, prov_name, "warehouse", wh, depth + 1)
            wb = wconn["binding"]
            binding["warehouse"] = f"s3://{wb['bucket']}/{wb.get('prefix', '')}"
        elif contract_name == "postgresql-database" and prov_service_name == "postgresql-cnpg":
            binding["host"] = f"{dns1123(prov_name)}-rw.{dns1123(ns)}.svc.cluster.local"
            binding["port"] = 5432
        binding.update(claim_values)
        return binding

    def load_template(self, template_file: str):
        path = self.templates_dir / f"{template_file}.py"
        if not path.is_file():
            return None
        spec = importlib.util.spec_from_file_location(f"template_{template_file}", path)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return mod

    def compile_platform(self, name: str) -> dict:
        ppath = self.root / "platforms" / f"{name}.yaml"
        if not ppath.is_file():
            raise CompileError(f"platform '{name}' introuvable ({ppath})")
        platform = load_yaml(ppath)
        if platform.get("kind") != "Platform":
            raise CompileError(f"{ppath}: kind attendu 'Platform'")
        results = {}
        skipped = []
        for rel_name, rel in platform["spec"].get("releases", {}).items():
            service = self.services.get(rel.get("service"))
            if not service:
                raise CompileError(f"release '{rel_name}': service '{rel.get('service')}' absent de catalog/services/")
            tpl_file = service.get("spec", {}).get("templateFile")
            tpl = self.load_template(tpl_file) if tpl_file else None
            if tpl is None:
                skipped.append(rel_name)
                continue
            connections = {}
            for slot, conn in rel.get("connections", {}).items():
                connections[slot] = self.resolve_connection(platform, rel_name, slot, conn)
            chart_name = service["spec"].get("chart", {}).get("name")
            chart_defaults = {}
            cvals = self.root / "charts" / chart_name / "values.yaml"
            if cvals.is_file():
                chart_defaults = load_yaml(cvals) or {}
            ctx = {
                "platform": name,
                "release": rel_name,
                "namespace": self.release_namespace(platform, rel),
                "service": rel.get("service"),
                "parameters": rel.get("parameters", {}),
                "connections": connections,
                "chart": service["spec"].get("chart", {}),
                "chart_defaults": chart_defaults,
                "binding_secret_name": binding_secret_name,
            }
            values = tpl.render(ctx)
            results[rel_name] = {
                "service": rel.get("service"),
                "templateFile": tpl_file,
                "connections": connections,
                "values": values,
            }
        return {"platform": platform, "releases": results, "skipped": skipped}

    def emit_cue(self, name: str, compiled: dict, outdir: Path) -> dict:
        platform = compiled["platform"]
        used_contracts = sorted({c["contract"] for r in compiled["releases"].values() for c in r["connections"].values()})
        contracts_lines = [
            f"// Schémas CUE des contrats utilisés, depuis catalog/contracts/ — généré par tools/compile_platform.py.",
            "package platform",
            "",
        ]
        for cname in used_contracts:
            contract = self.contracts[cname]
            def_name = "#contract_" + re.sub(r"[^a-zA-Z0-9_]", "_", cname) + "_binding"
            contracts_lines.append(f"{def_name}: {schema_struct_cue(contract['spec']['binding'])}")
            contracts_lines.append("")
        (outdir / "contracts.cue").write_text("\n".join(contracts_lines), encoding="utf-8")

        written = {}
        for rel_name, res in compiled["releases"].items():
            defs = {c: "#contract_" + re.sub(r"[^a-zA-Z0-9_]", "_", c) + "_binding" for c in used_contracts}
            lines = [
                f"// Bindings résolus et values pour la release '{rel_name}' (platform {name}) — généré par tools/compile_platform.py.",
                "package platform",
                "",
                f"{field_key(rel_name)}: {{",
                "\tbindings: {",
            ]
            for slot, conn in res["connections"].items():
                d = defs[conn["contract"]]
                lines.append(f"\t\t{field_key(slot)}: {d} & {{")
                lines += emit_cue(conn["binding"], 3)
                lines.append("\t\t}")
            lines.append("\t}")
            lines.append("\tvalues: {")
            lines += emit_cue(res["values"], 2)
            lines.append("\t}")
            lines.append("}")
            (outdir / f"{rel_name}.cue").write_text("\n".join(lines) + "\n", encoding="utf-8")
            written[rel_name] = res
        return written

    def values_yaml_text(self, name: str, rel_name: str, values: dict, cue_dir_rel: str, cue_bin: str | None) -> str:
        if cue_bin:
            proc = subprocess.run(
                [cue_bin, "export", cue_dir_rel, "-e", f"{rel_name}.values", "--out", "yaml"],
                cwd=self.root, capture_output=True, text=True,
            )
            if proc.returncode != 0:
                raise CompileError(f"cue export a échoué pour {name}/{rel_name}: {proc.stderr.strip()}")
            return proc.stdout
        header = (
            f"# Values générées par tools/compile_platform.py pour la platform '{name}', release '{rel_name}'.\n"
            "# Ne contient que les valeurs surchargées ; les secrets n'y figurent que comme références.\n"
        )
        return header + dump_yaml(values)

    def write_values(self, name: str, rel_name: str, values: dict, outdir: Path, cue_bin: str | None) -> Path:
        ypath = outdir / f"{rel_name}-values.yaml"
        ypath.write_text(self.values_yaml_text(name, rel_name, values, f"./generated/{name}", cue_bin), encoding="utf-8")
        return ypath


def find_cue() -> str | None:
    return shutil.which("cue")


def compile_one(root: Path, name: str, check: bool) -> int:
    compiler = Compiler(root)
    compiled = compiler.compile_platform(name)
    outdir = root / "generated" / name
    if not compiled["releases"]:
        print(f"[skip] {name}: aucune release avec un template implémenté "
              f"(traitées à part: {', '.join(compiled['skipped']) or 'aucune'})")
        return 0
    if check:
        cue_bin = find_cue()
        tmp = root / f".check-{name}"
        try:
            if tmp.exists():
                shutil.rmtree(tmp)
            tmp.mkdir(parents=True)
            compiler.emit_cue(name, compiled, tmp)
            expected = {}
            for p in sorted(tmp.iterdir()):
                expected[p.name] = p.read_text(encoding="utf-8")
            for rel_name, res in compiled["releases"].items():
                expected[f"{rel_name}-values.yaml"] = compiler.values_yaml_text(
                    name, rel_name, res["values"], f"./{tmp.relative_to(root)}", cue_bin)
            drift = []
            for fname, text in expected.items():
                cur = outdir / fname
                if not cur.is_file() or cur.read_text(encoding="utf-8") != text:
                    drift.append(fname)
            if drift:
                print(f"[check] {name}: generated/ n'est pas à jour: {', '.join(drift)}", file=sys.stderr)
                return 1
            print(f"[check] {name}: à jour")
            return 0
        finally:
            if tmp.exists():
                shutil.rmtree(tmp)
    outdir.mkdir(parents=True, exist_ok=True)
    cue_bin = find_cue()
    compiler.emit_cue(name, compiled, outdir)
    for rel_name, res in compiled["releases"].items():
        ypath = compiler.write_values(name, rel_name, res["values"], outdir, cue_bin)
        print(f"[gen] {name}: {ypath.relative_to(root)} ({res['service']})")
    for rel_name in compiled["skipped"]:
        print(f"[skip] {name}: release '{rel_name}' sans template implémenté (traitée à part)")
    if not cue_bin:
        print("[info] binaire `cue` absent : values YAML écrites par sérialisation Python du même modèle ; "
              "vérifiez avec `cue export ./generated/%s -e <release>.values --out yaml | diff - generated/%s/<release>-values.yaml`" % (name, name))
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("platforms", nargs="*", help="noms de platforms (défaut: toutes celles de platforms/)")
    ap.add_argument("--root", default=str(REPO_ROOT), help="racine du dépôt (défaut: racine du script)")
    ap.add_argument("--check", action="store_true", help="vérifie que generated/ est à jour sans écrire")
    args = ap.parse_args()
    root = Path(args.root).resolve()
    names = args.platforms or sorted(p.stem for p in (root / "platforms").glob("*.yaml"))
    rc = 0
    for name in names:
        try:
            rc |= compile_one(root, name, args.check)
        except CompileError as e:
            print(f"[err] {name}: {e}", file=sys.stderr)
            rc = 1
    return rc


if __name__ == "__main__":
    sys.exit(main())
