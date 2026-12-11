package serve

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/getargvio/argvio-go"
	"github.com/getargvio/argvio-go/cobrasdk"
	"github.com/spf13/cobra"

	"github.com/cerberauth/scimply/config"
)

func TestRouteTemplate(t *testing.T) {
	tests := []struct{ path, base, want string }{
		{"/Users", "", "/Users"},
		{"/users/2819c223-7f76-453a-919d-413861904646", "", "/Users/{id}"},
		{"/scim/v2/Groups/.search", "/scim/v2", "/Groups/.search"},
		{"/scim/v2/Groups/42/extra", "/scim/v2", "/Groups/{id}"},
		{"/scim/v2/Bulk", "/scim/v2", "/Bulk"},
		{"/scim/v2/Schemas/urn:ietf:params:scim:schemas:core:2.0:User", "/scim/v2", "/Schemas"},
		{"/scim/v2/ServiceProviderConfig", "/scim/v2", "/ServiceProviderConfig"},
		{"/CustomThings/42", "", ""},
		{"/elsewhere/Users", "/scim/v2", ""},
		{"/", "", ""},
	}
	for _, tt := range tests {
		if got := routeTemplate(tt.path, tt.base); got != tt.want {
			t.Errorf("routeTemplate(%q, %q) = %q, want %q", tt.path, tt.base, got, tt.want)
		}
	}
}

func TestServeSettings_AreFixedIdentifiers(t *testing.T) {
	cfg := &config.Config{}
	cfg.Store.Type = "postgres"
	cfg.Store.Postgres.DSN = "postgres://admin:hunter2@db.internal.example.com/scim"
	cfg.Auth.Type = "bearer_token"
	cfg.Server.BasePath = "/identity/scim"
	cfg.Server.TLS.CertFile, cfg.Server.TLS.KeyFile = "/etc/tls/cert.pem", "/etc/tls/key.pem"
	cfg.Telemetry.Endpoint = "https://otel.internal.example.com"

	got := serveSettings(cfg)
	want := map[string]string{
		"store": "postgres", "auth": "bearer_token", "tls": "on",
		"custom-base-path": "on", "otel-export": "on", "auto-migrate": "off",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("setting %q = %q, want %q", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("settings = %v, want exactly %v", got, want)
	}
}

func TestServeService_ReportsLifecycleSettingsAndOperations(t *testing.T) {
	coll, client := useCollector(t)
	ctx := context.Background()

	svc := client.StartService(ctx, "scimply serve", serviceOptions()...)
	ctx = argvio.ContextWithService(ctx, svc)

	cfg := &config.Config{}
	cfg.Store.Type = "postgres"
	cfg.Server.BasePath = "/scim/v2"
	recordServeStarted(ctx, cfg, time.Second)

	var inFlight int64
	h := withOperations(cfg.Server.BasePath, withRequestMetrics(ctx, cfg.Server.BasePath, nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		inFlight = requestsInFlight.Load()
		w.WriteHeader(http.StatusNotFound)
	})))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/scim/v2/Users/secret-id-123", nil))
	if inFlight != 1 || requestsInFlight.Load() != 0 {
		t.Errorf("in flight during = %d, after = %d, want 1 and 0", inFlight, requestsInFlight.Load())
	}

	svc.Stop(ctx, argvio.StopShutdown, 0)
	if err := client.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	metrics, logs := coll.get("/v1/metrics"), coll.get("/v1/logs")

	for _, want := range []string{"cli.service.started", "cli.service.config", "cli.setting.store", "postgres", "cli.service.stopped"} {
		if !strings.Contains(logs, want) {
			t.Errorf("expected %q in the logs sent", want)
		}
	}
	for _, want := range []string{"cli.operation.duration", "GET /Users/{id}", "client_error"} {
		if !strings.Contains(metrics, want) {
			t.Errorf("expected %q in the metrics sent", want)
		}
	}
	if strings.Contains(metrics, "secret-id-123") || strings.Contains(logs, "secret-id-123") {
		t.Error("a resource ID must never be sent")
	}
}

func TestServeCmd_IsReportedAsAServiceRun(t *testing.T) {
	coll, client := useCollector(t)

	root := &cobra.Command{Use: "scimply", SilenceErrors: true, SilenceUsage: true}
	root.AddCommand(NewServeCmd("test", "none", "unknown"))
	cobrasdk.InstrumentCobra(root, client)
	root.SetArgs([]string{"serve", "--config", "does-not-exist.yaml"})
	if err := root.Execute(); err == nil {
		t.Fatal("expected the missing config to fail the command")
	}
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	logs := coll.get("/v1/logs")
	for _, want := range []string{"cli.service.started", "cli.service.stopped", "error"} {
		if !strings.Contains(logs, want) {
			t.Errorf("expected %q in the logs sent", want)
		}
	}
}
