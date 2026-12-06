package server_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/cerberauth/scimply/schema"
	"github.com/cerberauth/scimply/server"
	"github.com/cerberauth/scimply/store"
)

const (
	userURN  = "urn:ietf:params:scim:schemas:core:2.0:User"
	patchURN = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
)

func assertError(t *testing.T, resp *http.Response, status int, scimType string) {
	t.Helper()
	body := readBody(t, resp)
	if resp.StatusCode != status {
		t.Fatalf("status %d, want %d: %s", resp.StatusCode, status, body)
	}
	if scimType != "" && !strings.Contains(body, `"scimType":"`+scimType+`"`) {
		t.Errorf("body %s does not carry scimType %q", body, scimType)
	}
}

func createUser(t *testing.T, s *server.Server, body string) map[string]interface{} {
	t.Helper()
	resp := doRequest(t, s, http.MethodPost, "/Users", body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user: %d %s", resp.StatusCode, readBody(t, resp))
	}
	var m map[string]interface{}
	decodeJSON(t, resp, &m)
	return m
}

func TestValidation_CreateRequiredAndTypes(t *testing.T) {
	s := newTestServer(t)

	assertError(t, doRequest(t, s, http.MethodPost, "/Users", `{"schemas":["`+userURN+`"],"displayName":"x"}`), 400, "invalidValue")
	assertError(t, doRequest(t, s, http.MethodPost, "/Users", `{"userName":123,"active":"yes"}`), 400, "invalidValue")
	assertError(t, doRequest(t, s, http.MethodPost, "/Users", `{"userName":"a","emails":"not-an-array"}`), 400, "invalidValue")
	assertError(t, doRequest(t, s, http.MethodPost, "/Users", `{"schemas":["urn:example:nope"],"userName":"a"}`), 400, "invalidValue")
	assertError(t, doRequest(t, s, http.MethodPost, "/Users",
		`{"schemas":["urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"],"userName":"a"}`), 400, "invalidValue")
	assertError(t, doRequest(t, s, http.MethodPost, "/Groups", `{"members":[]}`), 400, "invalidValue")
}

func TestValidation_SchemasAlwaysReturned(t *testing.T) {
	s := newTestServer(t)
	created := createUser(t, s, `{"userName":"alice"}`)
	schemas, _ := created["schemas"].([]interface{})
	if len(schemas) != 1 || schemas[0] != userURN {
		t.Errorf("create response schemas = %v", created["schemas"])
	}

	body := `{"userName":"bob","urn:ietf:params:scim:schemas:extension:enterprise:2.0:User":{"employeeNumber":"1"}}`
	created = createUser(t, s, body)
	if schemas, _ := created["schemas"].([]interface{}); len(schemas) != 2 {
		t.Errorf("extension URN should be added to schemas, got %v", created["schemas"])
	}
}

func TestValidation_ReadOnlyIgnoredOnCreateAndReplace(t *testing.T) {
	s := newTestServer(t)
	created := createUser(t, s, `{"userName":"alice","id":"forced","meta":{"version":"evil","location":"x"}}`)
	id := created["id"].(string)
	if id == "forced" {
		t.Error("client-supplied id must be ignored")
	}
	meta := created["meta"].(map[string]interface{})
	if meta["version"] == "evil" || meta["location"] == "x" {
		t.Errorf("client-supplied meta must be ignored: %v", meta)
	}

	resp := doRequest(t, s, http.MethodPut, "/Users/"+id, `{"userName":"alice","id":"other"}`)
	var replaced map[string]interface{}
	decodeJSON(t, resp, &replaced)
	if replaced["id"] != id {
		t.Errorf("PUT id = %v, want %s", replaced["id"], id)
	}
	assertError(t, doRequest(t, s, http.MethodPut, "/Users/"+id, `{"displayName":"no username"}`), 400, "invalidValue")
}

func TestValidation_PatchReadOnlyAndRequired(t *testing.T) {
	s := newTestServer(t)
	id := createUser(t, s, `{"userName":"alice"}`)["id"].(string)
	patch := func(ops string) *http.Response {
		return doRequest(t, s, http.MethodPatch, "/Users/"+id, `{"schemas":["`+patchURN+`"],"Operations":[`+ops+`]}`)
	}

	assertError(t, patch(`{"op":"replace","path":"id","value":"hijack"}`), 400, "mutability")
	assertError(t, patch(`{"op":"replace","path":"meta.created","value":"2000-01-01T00:00:00Z"}`), 400, "mutability")
	assertError(t, patch(`{"op":"replace","value":{"id":"hijack"}}`), 400, "mutability")
	assertError(t, patch(`{"op":"remove","path":"userName"}`), 400, "mutability")
	assertError(t, patch(`{"op":"replace","path":"active","value":"yes"}`), 400, "invalidValue")

	resp := patch(`{"op":"replace","path":"displayName","value":"Alice"}`)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("valid patch: status %d", resp.StatusCode)
	}
}

func newImmutableUserNameServer(t *testing.T) *server.Server {
	t.Helper()
	reg := schema.NewRegistry()
	reg.RegisterDefaults()
	user, _ := reg.SchemaByID(schema.UserSchemaURI)
	for i := range user.Attributes {
		if user.Attributes[i].Name == "userName" {
			user.Attributes[i].Mutability = schema.MutabilityImmutable
		}
	}
	s, err := server.New(server.WithStore(store.NewMemoryStore()), server.WithSchemaRegistry(reg))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestValidation_ImmutableAttribute(t *testing.T) {
	s := newImmutableUserNameServer(t)
	id := createUser(t, s, `{"userName":"alice"}`)["id"].(string)

	assertError(t, doRequest(t, s, http.MethodPut, "/Users/"+id, `{"userName":"changed"}`), 400, "mutability")
	assertError(t, doRequest(t, s, http.MethodPatch, "/Users/"+id,
		`{"schemas":["`+patchURN+`"],"Operations":[{"op":"replace","path":"userName","value":"changed"}]}`), 400, "mutability")

	resp := doRequest(t, s, http.MethodPut, "/Users/"+id, `{"userName":"alice","displayName":"same name"}`)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("PUT with unchanged immutable value: status %d, want 200", resp.StatusCode)
	}
}
