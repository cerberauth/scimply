package mongodb_test

import (
	"context"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/cerberauth/scimply/compliance"
	mongoconn "github.com/cerberauth/scimply/connector/mongodb"
	"github.com/cerberauth/scimply/schema"
	"github.com/cerberauth/scimply/server"
)

// TestComplianceSuite runs the SCIM compliance suite against the server backed
// by a real MongoDB database. It is skipped unless TEST_MONGODB_URI is set.
func TestComplianceSuite(t *testing.T) {
	uri := os.Getenv("TEST_MONGODB_URI")
	if uri == "" {
		t.Skip("TEST_MONGODB_URI not set; skipping integration test")
	}
	const database = "scimply_compliance_test"

	reg := schema.NewRegistry()
	reg.RegisterDefaults()

	s, err := mongoconn.New(
		mongoconn.WithURI(uri),
		mongoconn.WithDatabase(database),
		mongoconn.WithAutoMigrate(true),
		mongoconn.WithSchemaRegistry(reg),
		mongoconn.WithTimeout(10*time.Second),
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
		if client, err := mongo.Connect(options.Client().ApplyURI(uri)); err == nil {
			_ = client.Database(database).Drop(context.Background())
			_ = client.Disconnect(context.Background())
		}
	})

	srv, err := server.New(server.WithStore(s), server.WithSchemaRegistry(reg))
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	compliance.RunSuiteHandler(t, srv)
}
