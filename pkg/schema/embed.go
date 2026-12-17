package schema

import _ "embed"

// ExamV1SchemaJSON contains the embedded JSON Schema (Draft 2020-12) for urumi.dev/v1.
//
//go:embed exam.v1.schema.json
var ExamV1SchemaJSON []byte

// CatalogV1SchemaJSON contains the embedded JSON Schema (Draft 2020-12) for catalog.v1.
//
//go:embed catalog.v1.schema.json
var CatalogV1SchemaJSON []byte
