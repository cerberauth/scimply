package server_test

import (
	"net/http"
	"testing"
)

func post(t *testing.T, srvDo func(method, path, body string) *http.Response, path, body string) map[string]interface{} {
	t.Helper()
	resp := srvDo(http.MethodPost, path, body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST %s: status %d: %s", path, resp.StatusCode, readBody(t, resp))
	}
	var m map[string]interface{}
	decodeJSON(t, resp, &m)
	return m
}

func TestMembership_UserGroupsAndDelete(t *testing.T) {
	s := newTestServer(t)
	do := func(method, path, body string) *http.Response { return doRequest(t, s, method, path, body) }

	user := post(t, do, "/Users", `{"userName":"alice","displayName":"Alice"}`)
	other := post(t, do, "/Users", `{"userName":"bob"}`)
	uid, oid := user["id"].(string), other["id"].(string)
	group := post(t, do, "/Groups", `{"displayName":"Admins","members":[{"value":"`+uid+`"},{"value":"`+oid+`"}]}`)
	gid := group["id"].(string)

	// GET /Users/{id} derives groups.
	resp := do(http.MethodGet, "/Users/"+uid, "")
	var got map[string]interface{}
	decodeJSON(t, resp, &got)
	groups, _ := got["groups"].([]interface{})
	if len(groups) != 1 {
		t.Fatalf("groups = %v, want one entry", got["groups"])
	}
	g := groups[0].(map[string]interface{})
	if g["value"] != gid || g["display"] != "Admins" || g["type"] != "direct" || g["$ref"] == "" {
		t.Errorf("groups[0] = %v", g)
	}

	// Group members are enriched on read.
	resp = do(http.MethodGet, "/Groups/"+gid, "")
	decodeJSON(t, resp, &got)
	members := got["members"].([]interface{})
	m0 := members[0].(map[string]interface{})
	if m0["type"] != "User" || m0["$ref"] == nil || m0["display"] == nil {
		t.Errorf("members[0] not enriched: %v", m0)
	}

	// List derives groups too.
	resp = do(http.MethodGet, "/Users", "")
	var list struct {
		Resources []map[string]interface{} `json:"Resources"`
	}
	decodeJSON(t, resp, &list)
	for _, u := range list.Resources {
		if _, ok := u["groups"]; !ok {
			t.Errorf("list user %v has no groups", u["userName"])
		}
	}

	// Deleting a user removes it from the group.
	if resp := do(http.MethodDelete, "/Users/"+uid, ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE user: %d", resp.StatusCode)
	}
	resp = do(http.MethodGet, "/Groups/"+gid, "")
	decodeJSON(t, resp, &got)
	members = got["members"].([]interface{})
	if len(members) != 1 || members[0].(map[string]interface{})["value"] != oid {
		t.Errorf("members after delete = %v, want only %s", members, oid)
	}
}

func TestMembership_GroupsReadOnly(t *testing.T) {
	s := newTestServer(t)
	do := func(method, path, body string) *http.Response { return doRequest(t, s, method, path, body) }

	user := post(t, do, "/Users", `{"userName":"carol","groups":[{"value":"fake"}]}`)
	if _, ok := user["groups"]; ok {
		t.Errorf("client-supplied groups must be ignored on create, got %v", user["groups"])
	}
	id := user["id"].(string)

	resp := do(http.MethodPut, "/Users/"+id, `{"userName":"carol","groups":[{"value":"fake"}]}`)
	var put map[string]interface{}
	decodeJSON(t, resp, &put)
	if _, ok := put["groups"]; ok {
		t.Errorf("client-supplied groups must be ignored on replace, got %v", put["groups"])
	}

	resp = do(http.MethodPatch, "/Users/"+id,
		`{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"add","path":"groups","value":[{"value":"x"}]}]}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("PATCH groups: status %d, want 400", resp.StatusCode)
	}
}
