# cue-compiler

Alternative à [okdp-compiler](https://github.com/OKDP/okdp-compiler) : à partir d'un
chart upstream, définir des fichiers `values` surchargés et personnalisés à un
contexte particulier, incluant les informations de connexion et les identifiants
des produits existants.

## 1. CUE Compiler

**Rôle** : compiler une *platform* (ce qu'un gestionnaire demande) en fichiers
`values` Helm prêts à déployer pour les charts upstream des produits demandés.

**Ce que ça fait** :

- lit la platform (`platforms/<name>.yaml`, `kind: Platform`) et le `catalog/`
  imposé (services, contracts, provisioners) ;
- résout les `claims` / `claimRef` / `connectionRef` de chaque release en *bindings*
  conformes aux contrats : endpoints calculés depuis le provisioner, `thriftUri`,
  entrepôt, et **références de Secrets uniquement** — jamais de données en clair ;
- valide claims et bindings contre les contrats, et exprime le tout en **CUE**
  (schémas des contrats + bindings + values) : `cue vet` valide, `cue export`
  régénère le YAML ;
- fait produire les values de chaque chart par le **template du service**
  (`templates/<spec.templateFile>.py`) ;
- écrit le résultat sous `generated/<platform>/` : un fichier `values` **minimal**
  par release (uniquement les valeurs surchargées), directement utilisable avec
  `helm ... -f`.

**Ce que ça ne fait pas (encore)** : seules les releases dont le service a un
template implémenté sont compilées (actuellement : `trino`). Les dépendances
(SeaweedFS, Hive Metastore, PostgreSQL, ESO, ...) sont traitées à part — seules
les données nécessaires pour s'y connecter figurent dans les values du consommateur.

## 2. Structure

Le dépôt est un module CUE (`cue.mod/module.cue`, module
`github.com/gmndr/cue-compiler`).

```
catalog/                            # INPUT imposé : définition des concepts OKDP
├── services/                       #   ServiceDefinition (chart, connections, provisioners, templateFile)
├── contracts/                      #   Contract (claim + binding + secret, façon JSON schema)
├── provisioners/                   #   ProvisionerSet par contrat
└── charts/                         #   charts de binding OKDP (okdp-s3-binding, okdp-pg-binding, okdp-secrets)
platforms/                          # INPUT : claims d'un gestionnaire (kind: Platform)
├── trino-tenant.yaml               #   ex. Trino + Hive Metastore + S3 + PostgreSQL
└── jupyterhub-*.yaml
charts/trino/                       # chart upstream OFFICIEL trino 1.42.2 (appVersion 480)
tools/
├── compile_platform.py             # LE compilateur : platforms/ + catalog/ -> generated/<platform>/
└── values2cue.py                   # convertit un values.yaml -> base CUE (utilisé par trino-cue/)
templates/
└── trino.py                        # template de values du service trino (spec.templateFile: trino)
tests/                              # tests unitaires (moteur + template trino)
generated/<platform>/               # SORTIE du compilateur
└── trino-tenant/
    ├── contracts.cue               #   schémas CUE des contrats utilisés (depuis catalog/contracts/)
    ├── trino.cue                   #   bindings résolus (unifiés aux schémas) + values
    └── trino-values.yaml           #   values Helm minimales de la release trino
trino-cue/                          # approche historique par overrides CUE (voir §5)
cue.mod/module.cue                  # déclaration du module CUE
```

## 3. Usage

Pré-requis : `python3` + `PyYAML`. Recommandé : CLI `cue` (>= v0.9) pour la
validation/régénération CUE, et `helm` pour les smoke-tests.

Ordre des opérations, depuis la racine du dépôt :

```sh
# 1. Compiler les platforms (toutes, ou une seule)
python3 tools/compile_platform.py                  # toutes les platforms de platforms/
python3 tools/compile_platform.py trino-tenant     # une seule platform

# 2. Vérifier que les fichiers commités sous generated/ sont à jour (check CI)
python3 tools/compile_platform.py --check

# 3. Validation CUE : bindings conformes aux contrats, values régénérées à l'identique
cue vet ./generated/trino-tenant
cue export ./generated/trino-tenant -e trino.values --out yaml | diff - generated/trino-tenant/trino-values.yaml

# 4. Smoke-test du rendu Helm avec les values générées
helm template trino ./charts/trino -n okdp-demo -f generated/trino-tenant/trino-values.yaml

# 5. Déployer (voir §4)
helm upgrade --install trino ./charts/trino -n okdp-demo -f generated/trino-tenant/trino-values.yaml
```

Si le binaire `cue` est absent, le compilateur écrit le YAML par sérialisation du
même modèle CUE (le diff de l'étape 3 reste valide dès que `cue` est installé).

### Exemple : `trino-tenant`

Pour `platforms/trino-tenant.yaml`, le compilateur génère
`generated/trino-tenant/trino-values.yaml` :

- `server.workers: 0` (paramètre de la release) ;
- un seul catalogue `hive` : `hive.metastore.uri=thrift://hive.okdp-demo.svc.cluster.local:9083`
  (connexion `catalog` -> contrat `hive-metastore`), endpoint S3
  `http://s3.okdp-demo.svc.cluster.local:8333` (connexion `catalogStorage` -> contrat
  `s3-bucket`) ; les catalogues par défaut `tpch`/`tpcds` du chart sont annulés ;
- identifiants **uniquement en références de Secrets** : env `AWS_ACCESS_KEY_ID` /
  `AWS_SECRET_ACCESS_KEY` via `valueFrom.secretKeyRef` sur le Secret du binding
  `catalogStorageAccess` (`okdp-bind-trino-catalogstorageaccess`, clés
  `access-key-id` / `secret-access-key`), expansés dans le catalogue via
  `${AWS_ACCESS_KEY_ID}` / `${AWS_SECRET_ACCESS_KEY}` ; secret interne Trino via
  `okdp-bind-trino-internal` (clé `shared-secret`) et
  `internal-communication.shared-secret=${TRINO_SHARED_SECRET}`.

### Conventions

- Secret d'un binding : `okdp-bind-<release>-<slot>` (DNS-1123), clés du contrat
  (ex. `access-key-id`, `secret-access-key` pour `s3-access`).
- Endpoints fournisseurs calculés depuis release + namespace :
  `http://<release>.<ns>.svc.cluster.local:8333` (S3 SeaweedFS),
  `thrift://<release>.<ns>.svc.cluster.local:9083` (Hive Metastore),
  `<release>-rw.<ns>.svc.cluster.local:5432` (CloudNativePG).

### Ajouter un service

Créer `templates/<templateFile>.py` avec une fonction `render(ctx)` — `ctx` reçoit
`release`, `namespace`, `parameters`, `connections` (bindings résolus), `chart` et
`chart_defaults` — et renseigner `spec.templateFile` dans
`catalog/services/<service>.yaml`.

## 4. Plan de déploiement des applications

> **À définir** — section réservée.

Piste : déployer les releases d'une platform dans l'ordre de leurs dépendances
(d'abord les opérateurs/capacités : `eso`, `cnpg-operator` ; puis les provisioners :
`pg`, `s3`, `hive` ; enfin les consommateurs : `trino`), dans le namespace de la
platform (`spec.namespace` en `monoNamespace`), chacun avec :

```sh
helm upgrade --install <release> <chart> -n <namespace> -f generated/<platform>/<release>-values.yaml
```

Les bindings (Secrets `okdp-bind-...`) sont provisionnés par les charts de
`catalog/charts/` et référencés — jamais copiés en clair — par les values générées.

## 5. Compléments

### Tests

```sh
python3 -m unittest discover -s tests -v
```

- `tests/test_compile_platform.py` : le moteur (validation des contrats, résolution
  des connexions, émission CUE, `--check` et détection de dérive — via une
  fixture service/template, indépendante de Trino) ;
- `tests/test_trino_template.py` : le template trino (minimalité des values,
  propriétés du catalogue `hive`, invariant « aucun secret en clair », fichiers
  `generated/` à jour).

### Chart upstream Trino (1.42.2)

Le chart officiel est épinglé dans `charts/trino/` (version **1.42.2**, release
`trino-1.42.2` du dépôt [trinodb/charts](https://github.com/trinodb/charts)). Pour
le télécharger / mettre à jour :

```sh
# via helm (chart packagé officiel)
helm repo add trino https://trinodb.github.io/charts/
helm repo update
helm pull trino/trino --version 1.42.2 --untar --untardir charts

# via la release GitHub (sans helm)
gh release download trino-1.42.2 --repo trinodb/charts --dir /tmp
tar xzf /tmp/trino-1.42.2.tgz -C charts
```

### Approche historique `trino-cue/`

Avant le compilateur, les values étaient produites par surcharges CUE manuelles :
`trino-cue/cue/base/trino.cue` est généré depuis `charts/trino/values.yaml`
(`python3 tools/values2cue.py charts/trino/values.yaml trino-cue/cue/base/trino.cue base`),
puis fusionné avec des overrides (`overrides/dev`, `connexions`, `identifiants`) :

```sh
cue vet ./trino-cue/cue
cue export ./trino-cue/cue -e output --out yaml > trino-cue/generated/trino-values.yaml
cue export ./trino-cue/cue -e output --out yaml | diff - trino-cue/generated/trino-values.yaml
```

### Version CUE

Version de langage CUE épinglée : `v0.9.0` (compatible cue >= v0.9). Note : avec
cue >= v0.9, un argument répertoire relatif doit commencer par `./`
(`cue vet ./trino-cue/cue`) ; la forme par chemin de paquet fonctionne aussi :
`cue vet github.com/gmndr/cue-compiler/trino-cue/cue:main`.
