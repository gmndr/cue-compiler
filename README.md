# cue-compiler

Travaux dans le cadre des recherches d'alternatives à [okdp-compiler](https://github.com/OKDP/okdp-compiler).

## 1. CUE Compiler

**Rôle** : compiler une *platform* (ce qu'un gestionnaire demande) en fichiers `values` prêts à être déployés.

**Ce que ça fait** :

- lit les demandes des gestionnaires de plateformes (`platforms/<name>.yaml`) et le catalogue (`catalog/` et son contenu, `services`, `contracts`, `provisioners`)
- résout les `claims`, `claimRef` et `connectionRef` de chaque release en bindings conformes aux contrats
- valide les `claims` et `bindings` via les contrats et exprime le tout en format **CUE** (schémas des contrats + bindings + values)
- produit les `values` de chaque chart depuis le template du service
- écrit le résultat dans `generated/<platform>/` : un fichier `values` minimal par release et directement utilisable

**Ce que ça ne fait pas (encore)** :

Seules les releases dont le service a un template implémenté sont compilées.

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
charts/                             # charts upstream officiels
python/                             # MOTEUR Python
├── tools/
│   └── compile_platform.py         #   Compilateur : platforms/ + catalog/ -> python/generated/<platform>/
├── templates/                      #   Templates Python par service (spec.templateFile)
│   └── trino.py                    #     chargé dynamiquement par le compilateur
└── tests/                          #   tests unitaires (moteur + templates)
go/                                 # MOTEUR Go (CUE embarqué via cuelang.org/go, sans binaire `cue`)
├── main.go                         #   CLI : cd go && go run . [--root DIR] [--check] [platform ...]
├── templates/                      #   Templates Go par service (package templates)
│   ├── templates.go                #     map spec.templateFile -> fonction
│   └── trino.go                    #     template du service trino
└── engine_test.go                  #   tests unitaires
python/generated/<platform>/        # OUTPUT du moteur Python
go/generated/<platform>/            # OUTPUT du moteur Go
└── (par moteur)                    #     trino-tenant/
                                    #     ├── contracts.cue, <release>.cue   (bindings validés + values, CUE)
                                    #     ├── helm/     : <release>-values.yaml, plan.yaml, commands.sh
                                    #     ├── umbrella/ : Chart.yaml, values.yaml, commands.sh
                                    #     ├── argo/ : réservé pour ArgoCD
                                    #     └── flux/ : réservé pour Flux
cue.mod/module.cue                  # Déclaration du module CUE (les generated/**/*.cue en font partie)
```

Le chart upstream (`charts/trino/`) est **toujours nécessaire** : le compilateur lit son `values.yaml` comme valeurs par défaut du chart et Helm a besoin du chart lui-même pour déployer. Voir §4, étape 0, pour savoir quand le (re)tirer.

## 3. Prérequis

| Outil | Obligatoire | Pourquoi |
|---|---|---|
| `python3` (>= 3.8) + `PyYAML` (`pip install pyyaml`) | oui (moteur Python) | exécution du compilateur (`python/tools/compile_platform.py`) |
| `go` (>= 1.23) | oui (moteur Go) | moteur alternatif dans `go/` (`cd go && go run .`) : CUE embarqué via `cuelang.org/go`, **sans** binaire `cue` externe |
| **`cue` >= v0.9.0** | **oui** | les fichiers `values` YAML sont produits exclusivement par `cue export` et la validation par `cue vet` |
| `helm` | recommandé | smoke-tests (`helm template`) et déploiement (`helm upgrade --install`) |

Installation de `cue` (>= v0.9.0) :

```sh
# via Go
go install cuelang.org/go/cmd/cue@v0.9.0      # binaire dans $(go env GOPATH)/bin

# ou binaire précompilé : https://github.com/cuelang/cue/releases
```

Vérification : `cue version` doit afficher `v0.9.x` ou supérieur (le module CUE épingle le langage `v0.9.0`, voir §6).

```sh
# Moteur Python : PyYAML + binaire `cue` >= v0.9.0 requis
python3 -m pip install pyyaml
cue version

# Moteur Go : `go` >= 1.23 suffit, aucun binaire `cue` nécessaire pour compiler
go version
```

## 4. Usage

Ordre des opérations, depuis la racine du dépôt :

```sh
# 0. Disposer du chart upstream du produit dans une version souhaitée.
helm repo add trino https://trinodb.github.io/charts/ && helm repo update
helm pull trino/trino --version 1.42.2 --untar --untardir charts

# 1. Compiler toutes les platforms ou une seule (moteur Python)
python3 python/tools/compile_platform.py                  # toutes
python3 python/tools/compile_platform.py trino-tenant     # une seule

# 1bis. Idem (moteur Go)
cd go && go run .                  # toutes
cd go && go run . trino-tenant     # une seule

# 2. Vérifier que les fichiers dans python/generated/ ou go/generated/ sont à jour
python3 python/tools/compile_platform.py --check
cd go && go run . --check

# 3. Validation CUE : bindings conformes aux contrats, values régénérées à l'identique
cue vet ./go/generated/trino-tenant
cue export ./go/generated/trino-tenant -e trino.values --out yaml | diff - go/generated/trino-tenant/helm/trino-values.yaml

# 4. Smoke-test du rendu Helm avec les values générées
helm template trino ./charts/trino -n okdp-demo -f go/generated/trino-tenant/helm/trino-values.yaml

# 5. Déployer 
helm upgrade --install trino ./charts/trino -n okdp-demo -f go/generated/trino-tenant/helm/trino-values.yaml
```

### Exemple : `trino-tenant`

Pour `platforms/trino-tenant.yaml`, le compilateur génère `<moteur>/generated/trino-tenant/helm/trino-values.yaml` :

- `server.workers: 0` (paramètre de la release)
- un seul catalogue `hive` : `hive.metastore.uri=thrift://hive.okdp-demo.svc.cluster.local:9083` (connexion `catalog` -> contrat `hive-metastore`), endpoint S3
  `http://s3.okdp-demo.svc.cluster.local:8333` (connexion `catalogStorage` -> contrat `s3-bucket`)
- identifiants (dans des secrets) : env `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` via `valueFrom.secretKeyRef` sur le secret du binding `catalogStorageAccess` (`okdp-bind-trino-catalogstorageaccess`, clés `access-key-id` / `secret-access-key`), expansés dans le catalogue via `${AWS_ACCESS_KEY_ID}` / `${AWS_SECRET_ACCESS_KEY}`. Secret interne Trino via `okdp-bind-trino-internal` (clé `shared-secret`) et `internal-communication.shared-secret=${TRINO_SHARED_SECRET}`.

Mon moteur agit de manière déterministe pour évaluer certaines valeurs devant être fournies par des provisioners en suivant les conventions suivantes : 
- Secret d'un binding : `okdp-bind-<release>-<slot>` (DNS-1123), clés du contrat (ex. `access-key-id`, `secret-access-key` pour `s3-access`).
- Endpoints fournisseurs calculés depuis release + namespace :
  `http://<release>.<ns>.svc.cluster.local:8333` (S3 SeaweedFS),
  `thrift://<release>.<ns>.svc.cluster.local:9083` (Hive Metastore),
  `<release>-rw.<ns>.svc.cluster.local:5432` (CloudNativePG).

### Ajouter un service

Les templates sont spécifiques au langage du moteur.

- Moteur Python : créer `python/templates/<templateFile>.py` avec une fonction `render(ctx)` — `ctx` reçoit `release`, `namespace`, `parameters`, `connections` (bindings résolus), `chart` et `chart_defaults`.
- Moteur Go : créer `go/templates/<templateFile>.go` (package `templates`, fonction `func(ctx *Context) (map[string]interface{}, error)`) et l'enregistrer dans `templates.Registry` (`go/templates/templates.go`).

Dans les deux cas, renseigner `spec.templateFile` dans `catalog/services/<service>.yaml`.

## 5. Plan de déploiement des applications

Chaque compilation (Python ou Go) produit sous `<moteur>/generated/<platform>/` :

- `helm/` : les fichiers values (`<release>-values.yaml`) utilisables avec Helm, `plan.yaml` qui définit l'ordre topologique des releases (ex. `cnpg-operator → eso → pg → s3 → hive → trino`) et `commands.sh` (les commandes Helm ordonnées, exécutables depuis la racine du dépôt)
- `umbrella/` : l'umbrella chart généré (`Chart.yaml` avec une dépendance `alias`/`condition` par release, `values.yaml` avec les values nestées par release et `commands.sh`)
- `argo/`, `flux/` : répertoires réservés pour des output de type ArgoCD et Flux, pour plus tard

Deux façons de déployer une plate-forme dans l'ordre de ses dépendances :

**a) Plan ordonné** (commande par commande) :

```sh
python3 python/tools/compile_platform.py trino-tenant   # ou: cd go && go run . trino-tenant
sh python/generated/trino-tenant/helm/commands.sh       # ou: sh go/generated/trino-tenant/helm/commands.sh
```

chaque étape étant :

```sh
helm upgrade --install <release> <repository>/<chart> --version <version> -n <namespace> -f <moteur>/generated/<platform>/helm/<release>-values.yaml
```

**b) Umbrella chart** (une seule commande Helm) :

```sh
cd go && go run . trino-tenant
sh go/generated/trino-tenant/umbrella/commands.sh
helm dependency build go/generated/trino-tenant/umbrella
helm upgrade --install trino-tenant go/generated/trino-tenant/umbrella -n okdp-demo -f go/generated/trino-tenant/umbrella/values.yaml
```

## 6. Compléments

### Tests

```sh
python3 -m unittest discover -s python/tests -v   # moteur Python
cd go && go test ./...                            # moteur Go
```

- `python/tests/test_compile_platform.py` pour le moteur Python
- `go/engine_test.go` pour le moteur Go

### Version CUE

Version de langage CUE épinglée : `v0.9.0` (compatible cue >= v0.9). Note : avec cue >= v0.9, un argument répertoire relatif doit commencer par `./`
(`cue vet ./go/generated/trino-tenant`) ; la forme par chemin de paquet fonctionne aussi :

```sh
cue vet github.com/gmndr/cue-compiler/go/generated/trino-tenant
```
