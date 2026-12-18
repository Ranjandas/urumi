package schema

import _ "embed"

// ScenarioV1beta1SchemaJSON contains the embedded JSON Schema (Draft 2020-12) for a scenario manifest
// (urumi.dev/v1beta1, kind: Scenario).
//
//go:embed scenario.v1beta1.schema.json
var ScenarioV1beta1SchemaJSON []byte

// CatalogV1SchemaJSON contains the embedded JSON Schema (Draft 2020-12) for catalog.v1.
//
//go:embed catalog.v1.schema.json
var CatalogV1SchemaJSON []byte

// PackV1beta1SchemaJSON contains the embedded JSON Schema (Draft 2020-12) for a pack manifest
// (urumi.dev/v1beta1, kind: Pack).
//
//go:embed pack.v1beta1.schema.json
var PackV1beta1SchemaJSON []byte
