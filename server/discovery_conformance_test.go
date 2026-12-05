package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cerberauth/scimply/server"
)

func getMap(t *testing.T, s *server.Server, path string) map[string]interface{} {
	t.Helper()
	resp := doRequest(t, s, http.MethodGet, path, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d, want 200", path, resp.StatusCode)
	}
	var m map[string]interface{}
	decodeJSON(t, resp, &m)
	return m
}

func assertMeta(t *testing.T, m map[string]interface{}, resourceType string) {
	t.Helper()
	meta, _ := m["meta"].(map[string]interface{})
	if meta["resourceType"] != resourceType {
		t.Errorf("meta.resourceType = %v, want %s", meta["resourceType"], resourceType)
	}
	if loc, _ := meta["location"].(string); loc == "" {
		t.Errorf("meta.location missing for %s", resourceType)
	}
}

func TestDiscovery_Meta(t *testing.T) {
	s := newTestServer(t)

	assertMeta(t, getMap(t, s, "/ServiceProviderConfig"), "ServiceProviderConfig")
	assertMeta(t, getMap(t, s, "/ResourceTypes/User"), "ResourceType")
	assertMeta(t, getMap(t, s, "/Schemas/urn:ietf:params:scim:schemas:core:2.0:User"), "Schema")

	list := getMap(t, s, "/Schemas")
	for _, r := range list["Resources"].([]interface{}) {
		assertMeta(t, r.(map[string]interface{}), "Schema")
	}
	list = getMap(t, s, "/ResourceTypes")
	for _, r := range list["Resources"].([]interface{}) {
		assertMeta(t, r.(map[string]interface{}), "ResourceType")
	}
}

func TestServiceProviderConfig_AuthenticationSchemes(t *testing.T) {
	s := newTestServer(t)
	schemes, ok := getMap(t, s, "/ServiceProviderConfig")["authenticationSchemes"].([]interface{})
	if !ok || len(schemes) != 0 {
		t.Errorf("without auth: authenticationSchemes = %v, want empty array", schemes)
	}

	s = newTestServer(t, server.WithBearerTokens("secret"))
	req := httptest.NewRequest(http.MethodGet, "/ServiceProviderConfig", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var m map[string]interface{}
	decodeJSON(t, rec.Result(), &m)
	schemes, _ = m["authenticationSchemes"].([]interface{})
	if len(schemes) != 1 || schemes[0].(map[string]interface{})["type"] != "oauthbearertoken" {
		t.Errorf("with bearer auth: authenticationSchemes = %v", schemes)
	}
}

func TestDiscovery_FilterForbidden(t *testing.T) {
	s := newTestServer(t)
	for _, path := range []string{"/Schemas", "/ResourceTypes", "/ServiceProviderConfig"} {
		resp := doRequest(t, s, http.MethodGet, path+`?filter=name%20eq%20%22x%22`, "")
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s?filter: status %d, want 403", path, resp.StatusCode)
		}
	}
}

func TestMe_NotImplemented(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodGet, "/Me", "")
	if resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("GET /Me: status %d, want 501", resp.StatusCode)
	}
}
