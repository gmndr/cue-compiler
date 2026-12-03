package templates

import (
	"fmt"
	"sort"
	"strings"
)

// renderTrino est le portage Go de python/templates/trino.py (PR#6) : produit des
// values minimales pour le chart upstream charts/trino à partir des bindings
// résolus — jamais de donnée secrète en clair, uniquement des références de
// Secret Kubernetes (env valueFrom.secretKeyRef, ou expansion ${VAR} côté
// Trino).
func RenderTrino(ctx *Context) (map[string]interface{}, error) {
	catalogContracts := map[string]string{"hive-metastore": "hive"}

	values := map[string]interface{}{}
	if w, ok := ctx.Parameters["workers"]; ok {
		values["server"] = map[string]interface{}{"workers": w}
	}

	env := []interface{}{}
	seenEnv := map[string]bool{}
	addEnv := func(name string, secretRef map[string]interface{}) {
		if seenEnv[name] {
			return
		}
		seenEnv[name] = true
		env = append(env, map[string]interface{}{
			"name": name, "valueFrom": map[string]interface{}{"secretKeyRef": secretRef},
		})
	}

	internalSecret := map[string]interface{}{
		"name": ctx.BindingSecretName(ctx.Release, "internal"), "key": "shared-secret",
	}
	values["additionalConfigProperties"] = []interface{}{
		"internal-communication.shared-secret=${TRINO_SHARED_SECRET}",
	}
	addEnv("TRINO_SHARED_SECRET", internalSecret)

	catalogs := map[string]interface{}{}
	slots := make([]string, 0, len(ctx.Connections))
	for slot := range ctx.Connections {
		slots = append(slots, slot)
	}
	sort.Strings(slots)
	for _, slot := range slots {
		conn := ctx.Connections[slot]
		contract, _ := conn["contract"].(string)
		connector, ok := catalogContracts[contract]
		if !ok {
			continue
		}
		binding := asMap(conn["binding"])
		name, _ := conn["provisioner"].(string)
		if name == "" {
			name = contract
		}
		props := []string{"connector.name=" + connector}
		if contract == "hive-metastore" {
			props = append(props, "hive.metastore.uri="+fmt.Sprint(binding["thriftUri"]))
		}
		if storage, ok := ctx.Connections[slot+"Storage"]; ok {
			sb := asMap(storage["binding"])
			props = append(props, "hive.s3.endpoint="+fmt.Sprint(sb["endpoint"]))
			region := "us-east-1"
			if r, ok := sb["region"]; ok {
				region = fmt.Sprint(r)
			}
			props = append(props, "hive.s3.region="+region)
			pathStyle := true
			if ps, ok := sb["pathStyle"].(bool); ok {
				pathStyle = ps
			}
			props = append(props, fmt.Sprintf("hive.s3.path-style-access=%t", pathStyle))
		}
		if access, ok := ctx.Connections[slot+"StorageAccess"]; ok {
			ab := asMap(access["binding"])
			props = append(props,
				"hive.s3.aws-access-key=${AWS_ACCESS_KEY_ID}",
				"hive.s3.aws-secret-key=${AWS_SECRET_ACCESS_KEY}")
			addEnv("AWS_ACCESS_KEY_ID", asMap(ab["accessKeyIdSecretRef"]))
			addEnv("AWS_SECRET_ACCESS_KEY", asMap(ab["secretAccessKeySecretRef"]))
		}
		catalogs[name] = strings.Join(props, "\n") + "\n"
	}

	for k := range asMap(ctx.ChartDefaults["catalogs"]) {
		if _, exists := catalogs[k]; !exists {
			catalogs[k] = nil
		}
	}

	values["catalogs"] = catalogs
	values["env"] = env
	return values, nil
}
