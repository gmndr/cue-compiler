# Platforms

La notion de `releases` vient de https://github.com/OKDP/okdp-sandbox/tree/main/clusters/sandbox/releases.

Explication des YAML avec `kind: Platform` :

- `metadata.name` : le nom de la plateforme
- `metadata.description` : la description de la plateforme

- `spec.type` : `monoNamespace` ou `multiNamespace`, permet de définir si toutes les releases sont forcément dans le même namespace ou s'ils peuvent être dans des namespaces différents. Le mode `multiNamespace` implique d'utiliser un système de réplication des secrets entre les services connectés ensemble.
- `spec.namespace` : utilisable uniquement avec le `spec.type: monoNamespace` et permet de définir le namespace dans lequel toutes les releases sont déployées
- `spec.claims` : mapping des claims globaux pour cette plateforme avec en clé un nom de claim et en valeur un mapping :
  - `contract` : le nom du contrat demandé
  - `provisioner` : le nom de la release du *provisioner* qui doit répondre au *claim*
  - `values` : les paramètres demandé par le *claimer* normés par le contrat (tel que défini dans la spec https://github.com/OKDP/OKDP/blob/5efb1c5c87fc1f2cd2291aa5ceafe5f0bdccbcc8/docs/spec/connection.md?plain=1#L56)
- `spec.connections` : mapping des connections globales pour cette plateforme avec en clé un nom de connexion et en valeur un mapping :
  - `contract` : le nom du contrat
  - `properties` : les propriétés normés par le contrat (tel que défini dans la spec https://github.com/OKDP/OKDP/blob/5efb1c5c87fc1f2cd2291aa5ceafe5f0bdccbcc8/docs/spec/connection.md?plain=1#L54)
- `spec.releases` : mapping des releases à déployer pour cette plateforme avec en clé le nom de la release déployée et en valeur la configuration de la release :
  - `service` : le nom du service tel que défini dans le catalog de service `metadata.name`
  - `namespace` : utilisable uniquement avec le `spec.type: multiNamespace` et permet de définir le namespace dans lequel le service doit être déployé
  - `parameters` : les paramètres à utiliser pour déployer le chart du service
  - `connections` : mapping de connexion où chaque clé doit correspondre à une clé définie dans le catalog de service `spec.connections` et en valeur un mapping :
    - `claimRef` : un nom d'un claim existant créé via `spec.claims` de la plateforme
    - `connectionRef` : un nom d'une connexion existante créé via `spec.connections` de la plateforme
    - `claim` : création d'un claim avec un mapping comme défini dans `spec.claims`
