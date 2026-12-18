package desk

import (
	"fmt"
	"net/http"
	"net/http/httptest"
)

// OpenAPISpecJSON renders the complete OpenAPI 3.1 specification (including
// project-scoped work and plan-check routes) directly from the Huma v2 router
// without requiring a database connection.
func OpenAPISpecJSON() ([]byte, error) {
	const host = "127.0.0.1:8791"
	app := &App{project: "project"}
	h := app.Handler(host)
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/openapi.json", nil)
	req.Host = host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return nil, fmt.Errorf("openapi export failed with HTTP %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.Bytes(), nil
}
