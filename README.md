# cue-compiler

Travaux dans le cadre des recherches d'alternatives à [okdp-compiler](https://github.com/OKDP/okdp-compiler).

## 1. CUE Compiler

**Rôle** : compiler une *platform* (ce qu'un gestionnaire demande) en fichiers `values` Helm prêts à être déployés avec les charts upstream des produits demandés.

**Ce que ça fait** :

- lit les demandes des gestionnaires de plate-formes (`platforms/<name>.yaml`) et le catalogue (`catalog/` et son contenu, `services`, `contracts`, `provisioners`)
- résout les `claims`, `claimRef` et `connectionRef` de chaque release en bindings conformes aux contrats : endpoints calculés depuis le provisioner, `thriftUri`,
  entrepôt, et références de secrets uniquement
- valide les `claims` et `bindings` via les contrats et exprime le tout en format **CUE** (schémas des contrats + bindings + values) : `cue vet` valide, `cue export` génère le yaml ;
- produit les `values` de chaque chart depuis le template du service (`python/templates/<spec.templateFile>.py` pour Python, `go/templates/<spec.templateFile>.go` pour Go)
- écrit le résultat dans `generated/<platform>/` : un fichier `values` minimal par release et directement utilisable avec `helm ... -f`

**Ce que ça ne fait pas (encore)** :

Seules les releases dont le service a un template implémenté sont compilées (actuellement : `trino` et ses dépendances).

## 2. Structure

Le dépôt est un module CUE (`cue.mod/module.cue`).

```
catalog/                            # INPUT imposé : définitions des concepts OKDP
├── services/                       #   ServiceDefinition (chart, connections, provisioners, templateFile)
├── contracts/                      #   Contract (claim + binding + secret, façon JSON schema)
├── provisioners/                   #   ProvisionerSet par contrat
└── charts/                         #   Charts de binding OKDP (okdp-s3-binding, okdp-pg-binding, okdp-secrets)
platforms/                          # INPUT : claims d'un gestionnaire
├── trino-tenant.yaml               #   Ex. Trino + Hive Metastore + S3 + PostgreSQL
└── jupyterhub-*.yaml
charts/trino/                       # chart upstream OFFICIEL trino 1.42.2 (appVersion 480)
python/                             # MOTEUR Python
├── tools/
│   └── compile_platform.py         #   Compilateur : platforms/ + catalog/ -> generated/<platform>/
├── templates/                      #   Templates Python par service (spec.templateFile)
│   └── trino.py                    #     chargé dynamiquement par le compilateur
└── tests/                          #   tests unitaires (moteur + templates)
go/                                 # MOTEUR Go (CUE embarqué via cuelang.org/go, sans binaire `cue`)
├── main.go                         #   CLI : cd go && go run . [--root DIR] [--check] [platform ...]
├── engine.go, schema.go, cueemit.go, export.go  # moteur (résolution, validation, émission CUE, export)
├── templates/                      #   Templates Go par service (package templates)
│   ├── templates.go                #     registre Registry (map spec.templateFile -> fonction)
│   └── trino.go                    #     template du service trino
└── engine_test.go                  #   tests unitaires
generated/<platform>/               # OUTPUT du compilateur
└── trino-tenant/
    ├── contracts.cue               #   Schémas CUE des contrats utilisés (depuis catalog/contracts/)
    ├── trino.cue                   #   Bindings résolus (unifiés aux schémas) + values
    └── trino-values.yaml           #   Values Helm minimales de la release trino
cue.mod/module.cue                  # Déclaration du module CUE (les generated/**/*.cue en font partie)
```

Le chart upstream (`charts/trino/`) est **toujours nécessaire** : le compilateur lit
son `values.yaml` comme valeurs par défaut du chart (`chart_defaults`, ex. pour
annuler les catalogues `tpch`/`tpcds`), et `helm` a besoin du chart lui-même pour
rendre/déployer. Voir §4, étape 0, pour savoir quand le (re)tirer.

## 3. Prérequis

| Outil | Obligatoire | Pourquoi |
|---|---|---|
| `python3` (>= 3.8) + `PyYAML` (`pip install pyyaml`) | oui (moteur Python) | exécution du compilateur (`python/tools/compile_platform.py`) |
| `go` (>= 1.23) | oui (moteur Go) | moteur alternatif dans `go/` (`cd go && go run .`) : CUE embarqué via `cuelang.org/go`, **sans** binaire `cue` externe |
| **`cue` >= v0.9.0** | **oui** | les fichiers `values` YAML sont produits exclusivement par `cue export`, et la validation par `cue vet`. Sans le binaire `cue` dans le `PATH` (ou version < v0.9.0), le compilateur échoue avec une erreur explicite |
| `helm` | recommandé | smoke-tests (`helm template`) et déploiement (`helm upgrade --install`) |

Installation de `cue` (>= v0.9.0) :

```sh
# via Go
go install cuelang.org/go/cmd/cue@v0.9.0      # binaire dans $(go env GOPATH)/bin

# ou binaire précompilé : https://github.com/cuelang/cue/releases
```

Vérification : `cue version` doit afficher `v0.9.x` ou supérieur (le module CUE épingle
le langage `v0.9.0`, voir §6).

## 4. Usage

Voir §3 Prérequis — dont le binaire `cue` >= v0.9.0, **obligatoire** (sans lui, le compilateur échoue).
Recommandé : `helm` pour les smoke-tests et le déploiement.

Ordre des opérations, depuis la racine du dépôt :

```sh
# 0. Disposer du chart upstream du produit (déjà commité dans charts/ ; à re-tirer
#    uniquement en cas de changement de version du chart, ex. 1.42.2 -> x.y.z).
#    Quand : AVANT la première compilation (le compilateur lit charts/<chart>/values.yaml
#    comme valeurs par défaut) et avant tout déploiement (helm rend le chart).
helm repo add trino https://trinodb.github.io/charts/ && helm repo update
helm pull trino/trino --version 1.42.2 --untar --untardir charts   # voir §6 pour les alternatives

# 1. Compiler les platforms (toutes, ou une seule) — moteur Python
python3 python/tools/compile_platform.py                  # toutes les platforms de platforms/
python3 python/tools/compile_platform.py trino-tenant     # une seule platform

# 1bis. Idem avec le moteur Go (CUE embarqué ; produit les mêmes generated/)
cd go && go run .                  # toutes les platforms
cd go && go run . trino-tenant     # une seule platform

# 2. Vérifier que les fichiers commités sous generated/ sont à jour (check CI)
python3 python/tools/compile_platform.py --check
cd go && go run . --check

# 3. Validation CUE : bindings conformes aux contrats, values régénérées à l'identique
cue vet ./generated/trino-tenant
cue export ./generated/trino-tenant -e trino.values --out yaml | diff - generated/trino-tenant/trino-values.yaml

# 4. Smoke-test du rendu Helm avec les values générées
helm template trino ./charts/trino -n okdp-demo -f generated/trino-tenant/trino-values.yaml

# 5. Déployer (voir §5)
helm upgrade --install trino ./charts/trino -n okdp-demo -f generated/trino-tenant/trino-values.yaml
```

Le binaire `cue` étant un prérequis obligatoire (§3), les values YAML sont produites exclusivement par `cue export` (étape 3) : le diff de l'étape 3 valide que les fichiers commités sont à jour.

### Exemple : `trino-tenant`

Pour `platforms/trino-tenant.yaml`, le compilateur génère `generated/trino-tenant/trino-values.yaml` :

- `server.workers: 0` (paramètre de la release)
- un seul catalogue `hive` : `hive.metastore.uri=thrift://hive.okdp-demo.svc.cluster.local:9083` (connexion `catalog` -> contrat `hive-metastore`), endpoint S3
  `http://s3.okdp-demo.svc.cluster.local:8333` (connexion `catalogStorage` -> contrat `s3-bucket`)
- identifiants (dans des secrets) : env `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` via `valueFrom.secretKeyRef` sur le secret du binding `catalogStorageAccess` (`okdp-bind-trino-catalogstorageaccess`, clés `access-key-id` / `secret-access-key`), expansés dans le catalogue via `${AWS_ACCESS_KEY_ID}` / `${AWS_SECRET_ACCESS_KEY}`. Secret interne Trino via `okdp-bind-trino-internal` (clé `shared-secret`) et `internal-communication.shared-secret=${TRINO_SHARED_SECRET}`.

### Conventions

- Secret d'un binding : `okdp-bind-<release>-<slot>` (DNS-1123), clés du contrat (ex. `access-key-id`, `secret-access-key` pour `s3-access`).
- Endpoints fournisseurs calculés depuis release + namespace :
  `http://<release>.<ns>.svc.cluster.local:8333` (S3 SeaweedFS),
  `thrift://<release>.<ns>.svc.cluster.local:9083` (Hive Metastore),
  `<release>-rw.<ns>.svc.cluster.local:5432` (CloudNativePG).

### Ajouter un service

Les templates sont spécifiques au langage du moteur : deux arborescences dédiées.

- Moteur Python : créer `python/templates/<templateFile>.py` avec une fonction `render(ctx)` — `ctx` reçoit `release`, `namespace`, `parameters`, `connections` (bindings résolus), `chart` et `chart_defaults`.
- Moteur Go : créer `go/templates/<templateFile>.go` (package `templates`, fonction `func(ctx *Context) (map[string]interface{}, error)`) et l'enregistrer dans `templates.Registry` (`go/templates/templates.go`).

Dans les deux cas, renseigner `spec.templateFile` dans `catalog/services/<service>.yaml`.

## 5. Plan de déploiement des applications

> **En cours**

Objectif : déployer les releases d'une plate-forme dans l'ordre de leurs dépendances (d'abord les opérateurs/capacités : `eso`, `cnpg-operator` ; puis les provisioners :
`pg`, `s3`, `hive` ; enfin les consommateurs : `trino`), dans le namespace de la plate-forme (`spec.namespace` en `monoNamespace`), chacun avec :

```sh
helm upgrade --install <release> <chart> -n <namespace> -f generated/<platform>/<release>-values.yaml
```

Les bindings (secrets `okdp-bind-...`) sont provisionnés par les charts de `catalog/charts/` et référencés par les values générées.

## 6. Compléments

### Tests

```sh
python3 -m unittest discover -s python/tests -v   # moteur Python
cd go && go test ./...                            # moteur Go
```

- `python/tests/test_compile_platform.py` : le moteur Python (validation des contrats, résolution des connexions, émission CUE, `--check` et détection de dérive — via une fixture service/template, indépendante de Trino)
- `go/engine_test.go` : le moteur Go (mêmes invariants + template trino de bout en bout sur `trino-tenant`)

### Chart upstream Trino (1.42.2)

Le chart officiel est épinglé dans `charts/trino/` (version **1.42.2**, release `trino-1.42.2` du dépôt [trinodb/charts](https://github.com/trinodb/charts)). Il est utilisé à deux moments (voir §4, étape 0) : à la compilation (valeurs par défaut du chart lues par le compilateur) et au déploiement (rendu par `helm`). Pour le télécharger / mettre à jour :

```sh
# via helm (chart packagé officiel)
helm repo add trino https://trinodb.github.io/charts/
helm repo update
helm pull trino/trino --version 1.42.2 --untar --untardir charts

# via la release GitHub (sans helm)
gh release download trino-1.42.2 --repo trinodb/charts --dir /tmp
tar xzf /tmp/trino-1.42.2.tgz -C charts
```

### Version CUE

Version de langage CUE épinglée : `v0.9.0` (compatible cue >= v0.9). Note : avec cue >= v0.9, un argument répertoire relatif doit commencer par `./`
(`cue vet ./generated/trino-tenant`) ; la forme par chemin de paquet fonctionne aussi :

```sh
cue vet github.com/gmndr/cue-compiler/generated/trino-tenant
```
