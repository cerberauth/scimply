package postgres

import (
	"context"
	"os"
	"testing"

	"github.com/cerberauth/scimply/compliance"
	"github.com/cerberauth/scimply/schema"
	"github.com/cerberauth/scimply/server"
)

// TestComplianceSuite runs the SCIM compliance suite against the server backed
// by a real PostgreSQL database. It is skipped unless TEST_POSTGRES_DSN is set.
func TestComplianceSuite(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set; skipping integration test")
	}

	reg := schema.NewRegistry()
	reg.RegisterDefaults()

	s, err := New(
		WithDSN(dsn),
		WithAutoMigrate(true),
		WithSchemaRegistry(reg),
		WithTablePrefix("compliance_scim_"),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	if err := s.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() {
		for _, rt := range []string{"User", "Group"} {
			_, _ = s.pool.Exec(ctx, `DROP TABLE IF EXISTS `+quoteIdent(s.tableName(rt)))
		}
		_ = s.Close(ctx)
	})

	srv, err := server.New(server.WithStore(s), server.WithSchemaRegistry(reg))
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	compliance.RunSuiteHandler(t, srv)
}
