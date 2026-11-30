# Catalog services

Les notions de `roles`, `dependencies` et `values` viennent de https://github.com/OKDP/platform-packages/tree/main/packages/services.

Explication des YAML avec `kind: ServiceDefinition` :

- `metadata.name` : le nom du service
- `metadata.version` : la version du service
- `metadata.description` : la description du service

- `spec.chart` : le chart du service
- `spec.roles` : liste des rôles que ce service fournis (utilisé par `spec.dependencies` dans d'autre service)
- `spec.dependencies` : liste des dépendances vers d'autre service via référence à un des `spec.roles` d'un autre service
- `spec.connections` : mapping avec en clé un nom et en valeur `contracts` pour donner un mapping des contrats acceptés avec en valeur les paramètres par défaut du contrat et `required: true` si la connexion est obligatoire (par défaut optionnel)
- `spec.provisioners`: mapping des contrats que le service peut répondre via production d'une *connection* en tant que *provisioner* avec en valeur les paramètres par défaut du contrat
- `spec.templateFile` : donne le nom du fichier de template pour les values à générer pour le `spec.chart`
