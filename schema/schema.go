// Package schema holds the JSON Schema for circadian.yml.
package schema

import _ "embed"

// JSON is the schema document, embedded at build time.
//
//go:embed circadian.schema.json
var JSON []byte
