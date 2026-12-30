// Package contracts embeds the shared InfraForge/ArchLab JSON schemas so the
// CLI validates without needing a repository checkout. The JSON and Markdown
// files in this directory are the shared contract; this file is InfraForge-only.
package contracts

import _ "embed"

//go:embed experiment.schema.json
var ExperimentSchema []byte

//go:embed result.schema.json
var ResultSchema []byte
