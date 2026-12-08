// Package apidoc carries the API contract assets inside the binary. The
// documentation endpoints serve the committed OpenAPI document and the Swagger
// UI page; embedding them means a deployment needs nothing but the executable,
// which is all the distroless container image contains. Without this the
// handlers would read from a build-machine path that does not exist anywhere
// else.
package apidoc

import "embed"

// Assets holds the contract documents, keyed by the path they are committed at
// ("openapi.yaml" and "docs/swagger-ui.html").
//
//go:embed openapi.yaml
//go:embed docs/swagger-ui.html
var Assets embed.FS
