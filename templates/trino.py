"""Template values pour le service trino (catalog/services/trino.yaml, spec.templateFile: trino).

Produit des values minimales pour le chart upstream charts/trino : uniquement les
valeurs surchargées (paramètres de la release + connexions résolues), et jamais de
donnée secrète en clair — les identifiants ne passent que par des références de
Secret Kubernetes (env `valueFrom.secretKeyRef`, ou expansion `${VAR}` côté Trino).
"""

CATALOG_CONTRACTS = {
    "hive-metastore": "hive",
}


def _catalog_name(conn: dict) -> str:
    return conn.get("provisioner") or conn["contract"]


def render(ctx: dict) -> dict:
    values = {}
    params = ctx.get("parameters", {})
    if "workers" in params:
        values.setdefault("server", {})["workers"] = params["workers"]

    env = []
    seen_env = set()

    def add_env(name, secret_ref):
        if name in seen_env:
            return
        seen_env.add(name)
        env.append({"name": name, "valueFrom": {"secretKeyRef": secret_ref}})

    internal_secret = {"name": ctx["binding_secret_name"](ctx["release"], "internal"), "key": "shared-secret"}
    values["additionalConfigProperties"] = ["internal-communication.shared-secret=${TRINO_SHARED_SECRET}"]
    add_env("TRINO_SHARED_SECRET", internal_secret)

    catalogs = {}
    connections = ctx.get("connections", {})
    for slot, conn in connections.items():
        contract = conn["contract"]
        binding = conn["binding"]
        if contract not in CATALOG_CONTRACTS:
            continue
        connector = CATALOG_CONTRACTS[contract]
        name = _catalog_name(conn)
        props = [f"connector.name={connector}"]
        if contract == "hive-metastore":
            props.append(f"hive.metastore.uri={binding['thriftUri']}")
        storage = connections.get(slot + "Storage")
        access = connections.get(slot + "StorageAccess")
        if storage:
            sb = storage["binding"]
            props.append(f"hive.s3.endpoint={sb['endpoint']}")
            props.append(f"hive.s3.region={sb.get('region', 'us-east-1')}")
            props.append(f"hive.s3.path-style-access={'true' if sb.get('pathStyle', True) else 'false'}")
        if access:
            ab = access["binding"]
            props.append("hive.s3.aws-access-key=${AWS_ACCESS_KEY_ID}")
            props.append("hive.s3.aws-secret-key=${AWS_SECRET_ACCESS_KEY}")
            add_env("AWS_ACCESS_KEY_ID", ab["accessKeyIdSecretRef"])
            add_env("AWS_SECRET_ACCESS_KEY", ab["secretAccessKeySecretRef"])
        catalogs[name] = "\n".join(props) + "\n"

    for k in (ctx.get("chart_defaults") or {}).get("catalogs", {}):
        catalogs.setdefault(k, None)

    values["catalogs"] = catalogs
    values["env"] = env
    return values
