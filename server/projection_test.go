package server_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/cerberauth/scimply/schema"
	"github.com/cerberauth/scimply/server"
	"github.com/cerberauth/scimply/store"
)

const enterpriseURN = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"

func seedProjectionUser(t *testing.T) (id string, get func(query string) map[string]interface{}) {
	t.Helper()
	s := newTestServer(t)
	body := `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User","` + enterpriseURN + `"],
		"userName":"alice","displayName":"Alice","active":true,
		"name":{"givenName":"Alice","familyName":"Liddell"},
		"emails":[{"value":"a@x.io","type":"work"}],
		"` + enterpriseURN + `":{"employeeNumber":"42","department":"R&D"}}`
	resp := doRequest(t, s, http.MethodPost, "/Users", body)
	var created map[string]interface{}
	decodeJSON(t, resp, &created)
	id = created["id"].(string)
	return id, func(query string) map[string]interface{} {
		resp := doRequest(t, s, http.MethodGet, "/Users/"+id+query, "")
		var m map[string]interface{}
		decodeJSON(t, resp, &m)
		return m
	}
}

func TestProjection_Attributes(t *testing.T) {
	id, get := seedProjectionUser(t)

	m := get("?attributes=userName")
	if m["userName"] != "alice" || m["id"] != id || m["schemas"] == nil {
		t.Errorf("attributes=userName: missing userName/id/schemas in %v", m)
	}
	for _, k := range []string{"displayName", "emails", "name", "active"} {
		if _, ok := m[k]; ok {
			t.Errorf("attributes=userName: %q should be omitted", k)
		}
	}

	m = get("?attributes=" + url.QueryEscape("name.familyName,emails.value"))
	name := m["name"].(map[string]interface{})
	if name["familyName"] != "Liddell" || name["givenName"] != nil {
		t.Errorf("name = %v, want only familyName", name)
	}
	email := m["emails"].([]interface{})[0].(map[string]interface{})
	if email["value"] != "a@x.io" || email["type"] != nil {
		t.Errorf("emails[0] = %v, want only value", email)
	}

	m = get("?attributes=" + url.QueryEscape(enterpriseURN+":employeeNumber"))
	ext := m[enterpriseURN].(map[string]interface{})
	if ext["employeeNumber"] != "42" || ext["department"] != nil || m["userName"] != nil {
		t.Errorf("enterprise projection = %v", m)
	}
}

func TestProjection_ExcludedAttributes(t *testing.T) {
	_, get := seedProjectionUser(t)

	m := get("?excludedAttributes=emails,name.givenName")
	if _, ok := m["emails"]; ok {
		t.Error("emails should be excluded")
	}
	name := m["name"].(map[string]interface{})
	if name["givenName"] != nil || name["familyName"] != "Liddell" {
		t.Errorf("name = %v, want givenName removed", name)
	}
	if m["userName"] != "alice" {
		t.Error("userName should remain")
	}

	m = get("?excludedAttributes=" + url.QueryEscape(enterpriseURN))
	if _, ok := m[enterpriseURN]; ok {
		t.Error("enterprise extension should be excluded")
	}

	m = get("?excludedAttributes=id,userName&attributes=displayName")
	if m["displayName"] != "Alice" || m["userName"] != nil || m["id"] == nil {
		t.Errorf("attributes must win over excludedAttributes and id is always returned: %v", m)
	}
}

func TestProjection_ListAndWrite(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodPost, "/Users?attributes=userName", `{"userName":"bob","displayName":"Bob"}`)
	var created map[string]interface{}
	decodeJSON(t, resp, &created)
	if created["displayName"] != nil || created["userName"] != "bob" {
		t.Errorf("POST response not projected: %v", created)
	}

	resp = doRequest(t, s, http.MethodGet, "/Users?attributes=userName", "")
	var list struct {
		Resources []map[string]interface{} `json:"Resources"`
	}
	decodeJSON(t, resp, &list)
	if len(list.Resources) != 1 || list.Resources[0]["displayName"] != nil {
		t.Errorf("list not projected: %v", list.Resources)
	}
}

func TestProjection_ReturnedRequestOnlyWhenRequested(t *testing.T) {
	reg := schema.NewRegistry()
	reg.RegisterDefaults()
	user, _ := reg.SchemaByID(schema.UserSchemaURI)
	for i := range user.Attributes {
		if user.Attributes[i].Name == "nickName" {
			user.Attributes[i].Returned = schema.ReturnedRequest
		}
	}
	s, err := server.New(server.WithStore(store.NewMemoryStore()), server.WithSchemaRegistry(reg))
	if err != nil {
		t.Fatal(err)
	}
	resp := doRequest(t, s, http.MethodPost, "/Users", `{"userName":"carol","nickName":"cc"}`)
	var created map[string]interface{}
	decodeJSON(t, resp, &created)
	id := created["id"].(string)

	get := func(query string) map[string]interface{} {
		var m map[string]interface{}
		decodeJSON(t, doRequest(t, s, http.MethodGet, "/Users/"+id+query, ""), &m)
		return m
	}
	if _, ok := get("")["nickName"]; ok {
		t.Error("returned=request attribute must not be returned by default")
	}
	if get("?excludedAttributes=emails")["nickName"] != nil {
		t.Error("returned=request attribute must not be returned with excludedAttributes")
	}
	if get("?attributes=nickName")["nickName"] != "cc" {
		t.Error("returned=request attribute must be returned when listed in attributes")
	}
}
