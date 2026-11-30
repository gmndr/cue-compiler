// Bindings résolus et values pour la release 'trino' (platform trino-tenant) — généré par tools/compile_platform.py.
package platform

trino: {
	bindings: {
		catalog: #contract_hive_metastore_binding & {
			thriftUri: "thrift://hive.okdp-demo.svc.cluster.local:9083"
			warehouse: "s3://hive/"
		}
		catalogStorage: #contract_s3_bucket_binding & {
			access: "readwrite"
			region: "us-east-1"
			pathStyle: true
			prefix: ""
			endpoint: "http://s3.okdp-demo.svc.cluster.local:8333"
			bucket: "hive"
		}
		catalogStorageAccess: #contract_s3_access_binding & {
			access: "readwrite"
			accessKeyIdSecretRef: {
				name: "okdp-bind-trino-catalogstorageaccess"
				key: "access-key-id"
			}
			secretAccessKeySecretRef: {
				name: "okdp-bind-trino-catalogstorageaccess"
				key: "secret-access-key"
			}
			bucket: "hive"
		}
	}
	values: {
		server: {
			workers: 0
		}
		additionalConfigProperties: ["internal-communication.shared-secret=${TRINO_SHARED_SECRET}"]
		catalogs: {
			hive: "connector.name=hive\nhive.metastore.uri=thrift://hive.okdp-demo.svc.cluster.local:9083\nhive.s3.endpoint=http://s3.okdp-demo.svc.cluster.local:8333\nhive.s3.region=us-east-1\nhive.s3.path-style-access=true\nhive.s3.aws-access-key=${AWS_ACCESS_KEY_ID}\nhive.s3.aws-secret-key=${AWS_SECRET_ACCESS_KEY}\n"
			tpch: null
			tpcds: null
		}
		env: [{name: "TRINO_SHARED_SECRET", valueFrom: {secretKeyRef: {name: "okdp-bind-trino-internal", key: "shared-secret"}}}, {name: "AWS_ACCESS_KEY_ID", valueFrom: {secretKeyRef: {name: "okdp-bind-trino-catalogstorageaccess", key: "access-key-id"}}}, {name: "AWS_SECRET_ACCESS_KEY", valueFrom: {secretKeyRef: {name: "okdp-bind-trino-catalogstorageaccess", key: "secret-access-key"}}}]
	}
}
