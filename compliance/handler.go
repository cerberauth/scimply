package compliance

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// RunSuiteHandler runs the compliance suite against h served on a temporary
// HTTP server. It is meant for testing a SCIM handler (for example the scimply
// server on top of a given store) in-process.
func RunSuiteHandler(t *testing.T, h http.Handler) {
	t.Helper()

	ts := httptest.NewServer(h)
	defer ts.Close()

	RunSuite(t, SuiteConfig{BaseURL: ts.URL, HTTPClient: ts.Client()})
}
