// Compile une Platform (platforms/*.yaml) en fichiers values Helm minimaux, via le catalog/.
//
// Moteur Go de cue-compiler : portage de python/tools/compile_platform.py.
// La bibliothèque CUE est embarquée (cuelang.org/go) : plus besoin du binaire
// `cue` externe pour valider / exporter — `cue vet` reste utilisable sur
// generated/ (les fichiers CUE sont communs aux deux moteurs, à la racine).
//
// Pour chaque release d'une platform dont le service a un template implémenté
// (registre templates, ex. trino), le compilateur :
//  1. lit la platform et le catalog (services, contracts, provisioners) ;
//  2. résout chaque connection (claim / claimRef / connectionRef) en un binding
//     conforme au contrat (endpoints calculés, thriftUri, références de Secrets
//     — jamais de données en clair) ;
//  3. fait produire les values du chart par le template du service ;
//  4. écrit sous generated/<platform>/ :
//     - <release>.cue      : bindings validés contre les schémas CUE + values
//     - contracts.cue      : schémas CUE des contrats (depuis catalog/contracts/)
//     - <release>-values.yaml : values Helm, produites par évaluation CUE
//
// Usage (depuis la racine du dépôt) :
//
//	go run ./go [--root DIR] [--check] [platform ...]
//
//	platform : nom de fichier platforms/<platform>.yaml (défaut : toutes)
//	--check  : recompile et échoue si generated/ n'est pas à jour
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

func defaultRoot() string {
	_, thisFile, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), ".."))
}

func main() {
	root := flag.String("root", defaultRoot(), "racine du dépôt (défaut : racine du dépôt)")
	check := flag.Bool("check", false, "vérifie que go/generated/ est à jour sans écrire")
	flag.Parse()

	names := flag.Args()
	if len(names) == 0 {
		entries, err := filepath.Glob(filepath.Join(*root, "platforms", "*.yaml"))
		if err != nil {
			fmt.Fprintf(os.Stderr, "[err] glob platforms: %v\n", err)
			os.Exit(1)
		}
		for _, e := range entries {
			names = append(names, strings.TrimSuffix(filepath.Base(e), ".yaml"))
		}
		sort.Strings(names)
	}

	rc := 0
	for _, name := range names {
		if code := compileOne(*root, name, *check); code != 0 {
			rc = code
		}
	}
	os.Exit(rc)
}
