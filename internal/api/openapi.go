package api

import (
	_ "embed"
	"net/http"
)

// openAPI is the API's handwritten OpenAPI 3.1 document (O-7, D-67). Tests
// check that it describes exactly the implemented routes and that handler
// responses match its schemas.
//
//go:embed openapi.json
var openAPI []byte

// serveOpenAPI is GET /openapi.json (viewer). It is authenticated like
// every route but /health; the same file is in the repository at
// internal/api/openapi.json.
func serveOpenAPI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(openAPI)
}
