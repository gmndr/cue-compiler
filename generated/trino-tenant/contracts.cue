// Schémas CUE des contrats utilisés, depuis catalog/contracts/ — généré par tools/compile_platform.py.
package platform

#contract_hive_metastore_binding: {
	warehouse: string
	thriftUri: string =~ "^thrift://"
}

#contract_s3_access_binding: {
	bucket?: string
	access: "read" | "readwrite"
	accessKeyIdSecretRef: {
	name: string
	key: string
}
	secretAccessKeySecretRef: {
	name: string
	key: string
}
}

#contract_s3_bucket_binding: {
	access: "read" | "readwrite"
	endpoint: string
	region: "us-east-1" | (string)
	pathStyle: true | (bool)
	bucket: string
	prefix: "" | (string)
}
