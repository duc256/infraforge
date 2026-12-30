// Package infraforge embeds the source of the reference services, so the CLI can
// build their images without a repository checkout or a Go installation. It sits
// at the module root because go:embed cannot reach outside its own directory.
package infraforge

import "embed"

// Reference holds the files listed by internal/assets, which decides what is
// used. Directories may also contain tests; those are never extracted.
//
//go:embed go.mod go.sum .dockerignore build/reference.Dockerfile
//go:embed cmd/catalog-api cmd/load-balancer
//go:embed internal/hostinfo internal/httpx internal/reference internal/telemetry
var Reference embed.FS
