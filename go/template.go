package main

// TemplateContext est le contexte passé à un template de service : miroirs de
// ctx dans python/tools/compile_platform.py (python/templates/<name>.py).
type TemplateContext struct {
	Platform          string
	Release           string
	Namespace         string
	Service           string
	Parameters        map[string]interface{}
	Connections       map[string]map[string]interface{}
	Chart             map[string]interface{}
	ChartDefaults     map[string]interface{}
	BindingSecretName func(consumerRelease, slot string) string
}

// TemplateFunc produit les values minimales du chart d'un service à partir
// des bindings résolus. Équivalent Go de render(ctx) en Python.
type TemplateFunc func(ctx *TemplateContext) (map[string]interface{}, error)

// templates est le registre des templates de services, indexé par
// spec.templateFile (catalog/services/<service>.yaml). En Python, le moteur
// charge python/templates/<templateFile>.py dynamiquement ; en Go, chaque
// template est une fonction enregistrée ici.
var templates = map[string]TemplateFunc{
	"trino": renderTrino,
}
