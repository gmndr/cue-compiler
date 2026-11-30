# cue-compiler

Alternative à [okdp-compiler](https://github.com/OKDP/okdp-compiler) : à partir d'un
chart upstream, définir des fichiers `values` surchargés et personnalisés à un
contexte particulier (dev, prod, ...), incluant les informations de connexion
et les identifiants des produits existants.

## Structure

Le dépôt est un module CUE (`cue.mod/module.cue`, module
`github.com/gmndr/cue-compiler`).

```
catalog/                            # input imposé : services, contracts, provisioners, charts de binding
├── services/                       #   ServiceDefinition (chart, connections, provisioners, templateFile)
├── contracts/                      #   Contract (claim + binding + secret, façon JSON schema)
└── provisioners/                   #   ProvisionerSet par contrat
platforms/                          # input : claims d'un gestionnaire (kind: Platform)
charts/trino/                       # chart upstream OFFICIEL (trino 1.42.2, appVersion 480)
├── Chart.yaml                      #   version: 1.42.2
├── values.yaml                     #   values officielles par défaut (source de vérité)
└── templates/                      #   templates Helm du chart
tools/values2cue.py                 # convertit values.yaml -> base CUE (valeurs par défaut)
tools/compile_platform.py           # compile platforms/ + catalog/ -> generated/<platform>/ (voir ci-dessous)
templates/<service>.py              # template de values d'un service (nom = spec.templateFile du service)
trino-cue/cue/
├── main.cue                        # point d'entrée : output: dev.trino
├── base/trino.cue                  # GÉNÉRÉ depuis charts/trino/values.yaml (défauts du chart)
└── overrides/
    ├── dev/trino.cue               # surcharges du contexte "dev" (fusion avec base)
    ├── connexions/                 # connexions externes (postgres, s3, ...)
    └── identifiants/               # identifiants / secrets (à surcharger par env)
trino-cue/generated/trino-values.yaml   # values surchargées générées (official + dev)
generated/<platform>/               # values générées par le compilateur (voir ci-dessous)
└── trino-tenant/
    ├── contracts.cue               #   schémas CUE des contrats utilisés (depuis catalog/contracts/)
    ├── trino.cue                   #   bindings résolus (unifiés aux schémas) + values
    └── trino-values.yaml           #   values Helm minimales de la release trino
tests/                              # tests unitaires du compilateur
```

Pour ajouter un contexte (ex. `prod`), créer `overrides/prod/trino.cue`
(paquet `prod`) et pointer `main.cue` dessus.

## Chart upstream (Trino 1.42.2)

Le chart officiel est téléchargé dans `charts/trino/` (version épinglée :
**1.42.2**, release `trino-1.42.2` du dépôt
[trinodb/charts](https://github.com/trinodb/charts)).

Pour le télécharger / mettre à jour (depuis la racine du dépôt) :

```sh
# Méthode 1 : via helm (chart packagé officiel)
helm repo add trino https://trinodb.github.io/charts/
helm repo update
helm pull trino/trino --version 1.42.2 --untar --untardir charts

# Méthode 2 : via la release GitHub (sans helm)
gh release download trino-1.42.2 --repo trinodb/charts --dir /tmp
tar xzf /tmp/trino-1.42.2.tgz -C charts

# Méthode 3 : source du chart au tag correspondant
git clone --depth 1 --branch trino-1.42.2 https://github.com/trinodb/charts /tmp/trinodb-charts
cp -r /tmp/trinodb-charts/charts/trino charts/trino
```

Après un changement de version du chart, régénérer la base CUE à partir du
`values.yaml` officiel :

```sh
python3 tools/values2cue.py charts/trino/values.yaml trino-cue/cue/base/trino.cue base
cue fmt trino-cue/cue/base/trino.cue
```

Chaque valeur du `values.yaml` officiel devient une valeur par défaut CUE
(`*valeur | _`), ce qui permet aux overrides de contexte de la surcharger par
unification — le fichier de values généré est donc basé sur le values officiel
par défaut du chart.

## Générer les values (workflow)

Depuis la racine du dépôt, en 3 étapes :

```sh
# 1. Valider le paquet CUE (aucune sortie, code de retour 0 = OK)
cue vet ./trino-cue/cue
cue vet ./...                       # optionnel : valide tous les paquets du module

# 2. Générer le fichier values à partir du champ `output` de main.cue
cue export ./trino-cue/cue -e output --out yaml > trino-cue/generated/trino-values.yaml

# 3. Vérifier que le fichier commité est à jour (aucune différence = OK)
cue export ./trino-cue/cue -e output --out yaml | diff - trino-cue/generated/trino-values.yaml
```

Détail des options d'export :

- `-e output` (`--expression`) : exporte uniquement le champ `output` (le bloc
  `trino` fusionné base + override) — sans lui, le YAML contiendrait une clé
  enveloppe `output:` inutilisable directement comme values Helm ;
- `--out yaml` : force la sortie YAML pour le fichier `.yaml` ;
- `> trino-cue/generated/trino-values.yaml` : écrit le résultat dans le fichier
  généré du produit.

> Note : avec cue >= v0.9, un argument répertoire relatif doit commencer par
> `./` (`cue vet ./trino-cue/cue`). La forme nue `cue vet trino-cue/cue` est
> interprétée comme un chemin d'import et rejetée par la CLI
> (« standard library import path ... cannot be imported as a CUE package »).
> La forme par chemin de paquet fonctionne aussi :
> `cue vet github.com/gmndr/cue-compiler/trino-cue/cue:main`.

Version de langage CUE épinglée : `v0.9.0` (compatible cue >= v0.9).

## Compiler une platform (génération des values depuis platforms/ + catalog/)

`tools/compile_platform.py` lit une platform `platforms/<name>.yaml` et le `catalog/`
(services, contracts, provisioners), résout les `claims`/`connections` de chaque release
en *bindings* conformes aux contrats (endpoints du provisioner, `thriftUri`, références
de Secrets), puis fait produire les values du chart par le template du service
(`templates/<spec.templateFile>.py`, actuellement uniquement `trino`).

Seules les releases dont le service a un template implémenté produisent des values ; les
dépendances (SeaweedFS, Hive Metastore, PostgreSQL, ESO, ...) sont traitées à part —
seules les données nécessaires pour s'y connecter figurent dans les values générées.

Sous `generated/<platform>/` :

- `<release>-values.yaml` : values Helm **minimales** du chart upstream de la release
  (uniquement les valeurs surchargées) ; **aucune donnée secrète en clair**, les
  identifiants n'y figurent que comme références (`env[].valueFrom.secretKeyRef`,
  ou expansion `${VAR}` côté Trino pour `internal-communication.shared-secret` et
  `hive.s3.aws-access-key`/`hive.s3.aws-secret-key`) ;
- `<release>.cue` + `contracts.cue` : bindings résolus, validés par unification contre
  les schémas CUE des contrats (`cue vet`), et les values (source canonique CUE).

```sh
python3 tools/compile_platform.py                 # compile toutes les platforms de platforms/
python3 tools/compile_platform.py trino-tenant    # une seule platform
python3 tools/compile_platform.py --check         # échoue si generated/ n'est pas à jour

# validation CUE des bindings contre les contrats, et re-génération des values
cue vet ./generated/trino-tenant
cue export ./generated/trino-tenant -e trino.values --out yaml | diff - generated/trino-tenant/trino-values.yaml

# rendu de smoke-test du chart avec les values générées
helm template trino ./charts/trino -n okdp-demo -f generated/trino-tenant/trino-values.yaml

# tests unitaires
python3 -m unittest discover -s tests
```

Conventions de nommage : le Secret d'un binding est `okdp-bind-<release>-<slot>`
(DNS-1123, ex. `okdp-bind-trino-catalogstorageaccess`), avec les clés du contrat
(ex. `access-key-id`, `secret-access-key`) ; le secret interne du service trino est
référencé via `okdp-bind-<release>-internal` (clé `shared-secret`).

Pour ajouter un service : créer `templates/<templateFile>.py` avec une fonction
`render(ctx)` recevant `parameters`, `connections` (bindings résolus) et
`chart_defaults`, et renseigner `spec.templateFile` dans `catalog/services/<service>.yaml`.
