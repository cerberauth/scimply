package server_test

import (
	"testing"

	"github.com/cerberauth/scimply/compliance"
	"github.com/cerberauth/scimply/schema"
	"github.com/cerberauth/scimply/server"
	"github.com/cerberauth/scimply/store"
)

// TestComplianceSuite runs the SCIM compliance suite against the server backed
// by the in-memory store.
func TestComplianceSuite(t *testing.T) {
	reg := schema.NewRegistry()
	reg.RegisterDefaults()

	srv, err := server.New(
		server.WithStore(store.NewMemoryStore()),
		server.WithSchemaRegistry(reg),
	)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}

	compliance.RunSuiteHandler(t, srv)
}
