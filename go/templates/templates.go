// Package templates contient les templates de values des services data,
// spécifiques au moteur Go (les templates Python vivent dans python/templates/).
//
// Chaque service déclare son template via spec.templateFile dans
// catalog/services/<service>.yaml ; le moteur consulte Registry.
package templates

// Context est le contexte passé à un template de service : miroir de ctx
// dans python/tools/compile_platform.py (python/templates/<name>.py).
type Context struct {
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
type TemplateFunc func(ctx *Context) (map[string]interface{}, error)

// Registry indexe les templates par spec.templateFile.
var Registry = map[string]TemplateFunc{
	"trino": RenderTrino,
}

func asMap(v interface{}) map[string]interface{} {
	if m, ok := v.(map[string]interface{}); ok {
		return m
	}
	return map[string]interface{}{}
}
