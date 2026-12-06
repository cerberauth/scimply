package mysql_test

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/cerberauth/scimply/compliance"
	mysqlconn "github.com/cerberauth/scimply/connector/mysql"
	"github.com/cerberauth/scimply/schema"
	"github.com/cerberauth/scimply/server"
)

// TestComplianceSuite runs the SCIM compliance suite against the server backed
// by a real MySQL database. It is skipped unless TEST_MYSQL_DSN is set.
func TestComplianceSuite(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN not set; skipping integration test")
	}
	const prefix = "compliance_scim_"

	reg := schema.NewRegistry()
	reg.RegisterDefaults()

	s, err := mysqlconn.New(
		mysqlconn.WithDSN(dsn),
		mysqlconn.WithAutoMigrate(true),
		mysqlconn.WithSchemaRegistry(reg),
		mysqlconn.WithTablePrefix(prefix),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close(context.Background())
		if db, err := sql.Open("mysql", dsn); err == nil {
			defer func() { _ = db.Close() }()
			for _, table := range []string{"users", "groups"} {
				_, _ = db.Exec("DROP TABLE IF EXISTS `" + prefix + table + "`")
			}
		}
	})

	srv, err := server.New(server.WithStore(s), server.WithSchemaRegistry(reg))
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	compliance.RunSuiteHandler(t, srv)
}
