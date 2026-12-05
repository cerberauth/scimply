package compliance

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const (
	opReplace        = "replace"
	operationsAttr   = "Operations"
	patchOpSchema    = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	bulkSchemaURI    = "urn:ietf:params:scim:api:messages:2.0:BulkRequest"
	scimTypeAttr     = "scimType"
	displayNameAttr  = "displayName"
	passwordAttr     = "password"
	metaAttr         = "meta"
	totalResultsAttr = "totalResults"
)

func patchBody(ops ...map[string]interface{}) map[string]interface{} {
	items := make([]interface{}, len(ops))
	for i, op := range ops {
		items[i] = op
	}
	return map[string]interface{}{schemasAttr: []interface{}{patchOpSchema}, operationsAttr: items}
}

// mustCreate POSTs body to path and returns the new resource, its id and the
// response. A failed creation fails the test with the server's answer, and the
// resource is deleted when the test ends.
func mustCreate(t *testing.T, cfg SuiteConfig, path string, body map[string]interface{}) (id string, resource map[string]interface{}, resp *http.Response) {
	t.Helper()
	resp = doRequest(t, cfg, http.MethodPost, path, body)
	mustDecodeJSON(t, resp, &resource)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST %s: expected 201, got %d (%v)", path, resp.StatusCode, resource)
	}
	id = checkID(t, resource)
	if id == "" {
		t.FailNow()
	}
	t.Cleanup(func() { drainAndClose(doRequest(t, cfg, http.MethodDelete, path+"/"+id, nil)) })
	return id, resource, resp
}

func getResource(t *testing.T, cfg SuiteConfig, path string) (*http.Response, map[string]interface{}) {
	t.Helper()
	resp := doRequest(t, cfg, http.MethodGet, path, nil)
	var body map[string]interface{}
	mustDecodeJSON(t, resp, &body)
	return resp, body
}

func expectStatus(t *testing.T, resp *http.Response, want int, scimType string) {
	t.Helper()
	var body map[string]interface{}
	mustDecodeJSON(t, resp, &body)
	if resp.StatusCode != want {
		t.Errorf("expected HTTP %d, got %d (scimType %v, detail %v)", want, resp.StatusCode, body[scimTypeAttr], body["detail"])
		return
	}
	if scimType != "" && body[scimTypeAttr] != scimType {
		t.Errorf("expected scimType %q, got %v", scimType, body[scimTypeAttr])
	}
}

// testReturnedNever checks that attributes defined with returned "never"
// (password) are not echoed (RFC 7643 §7).
func testReturnedNever(t *testing.T, cfg SuiteConfig) {
	t.Helper()
	user := NewTestUser(uniqueSuffix(t, ""))
	user[passwordAttr] = "S3cret-value!"
	id, created, _ := mustCreate(t, cfg, "/Users", user)

	if _, ok := created[passwordAttr]; ok {
		t.Errorf("POST response must not contain %q", passwordAttr)
	}
	_, got := getResource(t, cfg, "/Users/"+id)
	if _, ok := got[passwordAttr]; ok {
		t.Errorf("GET response must not contain %q", passwordAttr)
	}
}

// testSchemaValidation checks required attributes, types and mutability
// (RFC 7643 §2.2; RFC 7644 §3.3, §3.5.2).
func testSchemaValidation(t *testing.T, cfg SuiteConfig) {
	t.Helper()

	missing := map[string]interface{}{schemasAttr: []interface{}{userSchemaURI}, displayNameAttr: "no userName"}
	expectStatus(t, doRequest(t, cfg, http.MethodPost, "/Users", missing), http.StatusBadRequest, "")

	wrongTypes := NewTestUser(uniqueSuffix(t, "types"))
	wrongTypes[userNameAttr] = 123
	wrongTypes["active"] = "yes"
	expectStatus(t, doRequest(t, cfg, http.MethodPost, "/Users", wrongTypes), http.StatusBadRequest, "")

	id, _ := createUser(t, cfg, uniqueSuffix(t, ""))
	if id == "" {
		return
	}
	readOnly := patchBody(map[string]interface{}{"op": opReplace, pathAttr: "id", "value": "hijack"})
	expectStatus(t, doRequest(t, cfg, http.MethodPatch, "/Users/"+id, readOnly), http.StatusBadRequest, "mutability")

	_, got := getResource(t, cfg, "/Users/"+id)
	if got["id"] != id {
		t.Errorf("id changed to %v after a rejected patch", got["id"])
	}
}

// testETags checks meta.version, If-Match and If-None-Match (RFC 7644 §3.14).
func testETags(t *testing.T, cfg SuiteConfig) {
	t.Helper()
	if cfg.SkipETags {
		t.Skip("ETags skipped by configuration")
	}

	user := NewTestUser(uniqueSuffix(t, ""))
	user[metaAttr] = map[string]interface{}{"version": "evil"}
	id, _, resp := mustCreate(t, cfg, "/Users", user)
	etag := resp.Header.Get("ETag")

	if etag == "" || strings.Contains(etag, "evil") {
		t.Fatalf("POST must return a server-generated ETag, got %q", etag)
	}
	path := "/Users/" + id

	stale := doRequestWithHeaders(t, cfg, http.MethodPut, path, NewTestUser(uniqueSuffix(t, "new")), map[string]string{"If-Match": `W/"stale"`})
	expectStatus(t, stale, http.StatusPreconditionFailed, "")

	resp = doRequestWithHeaders(t, cfg, http.MethodGet, path, nil, map[string]string{"If-None-Match": etag})
	drainAndClose(resp)
	if resp.StatusCode != http.StatusNotModified {
		t.Errorf("GET with matching If-None-Match: expected 304, got %d", resp.StatusCode)
	}

	resp = doRequestWithHeaders(t, cfg, http.MethodPut, path, NewTestUser(uniqueSuffix(t, "new")), map[string]string{"If-Match": etag})
	drainAndClose(resp)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("PUT with matching If-Match: expected 200, got %d", resp.StatusCode)
	}
}

// testUniquenessOnWrite checks userName uniqueness on PUT and PATCH
// (RFC 7643 §4.1.1, RFC 7644 §3.12).
func testUniquenessOnWrite(t *testing.T, cfg SuiteConfig) {
	t.Helper()
	aliceID, alice := createUser(t, cfg, uniqueSuffix(t, "alice"))
	bobID, bob := createUser(t, cfg, uniqueSuffix(t, "bob"))
	if aliceID == "" || bobID == "" {
		return
	}
	aliceName := alice[userNameAttr].(string)

	replacement := NewTestUser(uniqueSuffix(t, "bob"))
	replacement[userNameAttr] = aliceName
	expectStatus(t, doRequest(t, cfg, http.MethodPut, "/Users/"+bobID, replacement), http.StatusConflict, "uniqueness")

	patch := patchBody(map[string]interface{}{"op": opReplace, pathAttr: userNameAttr, "value": aliceName})
	expectStatus(t, doRequest(t, cfg, http.MethodPatch, "/Users/"+bobID, patch), http.StatusConflict, "uniqueness")

	_, got := getResource(t, cfg, "/Users/"+bobID)
	if got[userNameAttr] != bob[userNameAttr] {
		t.Errorf("userName changed to %v after rejected writes", got[userNameAttr])
	}
}

// testAttributeProjection checks attributes / excludedAttributes (RFC 7644 §3.9).
func testAttributeProjection(t *testing.T, cfg SuiteConfig) {
	t.Helper()
	id, _ := createUser(t, cfg, uniqueSuffix(t, ""))
	if id == "" {
		return
	}

	_, got := getResource(t, cfg, "/Users/"+id+"?attributes=userName")
	if got[userNameAttr] == nil || got["id"] != id {
		t.Errorf("attributes=userName must keep userName and id, got %v", got)
	}
	for _, k := range []string{"emails", "name", "active"} {
		if _, ok := got[k]; ok {
			t.Errorf("attributes=userName must omit %q", k)
		}
	}

	_, got = getResource(t, cfg, "/Users/"+id+"?excludedAttributes=emails")
	if _, ok := got["emails"]; ok {
		t.Errorf("excludedAttributes=emails must omit emails")
	}
	if got[userNameAttr] == nil {
		t.Errorf("excludedAttributes=emails must keep userName")
	}

	_, list := getResource(t, cfg, "/Users?attributes=userName&count=5")
	items, _ := list[resourcesAttr].([]interface{})
	for _, item := range items {
		if m, ok := item.(map[string]interface{}); ok {
			if _, has := m["emails"]; has {
				t.Errorf("list with attributes=userName must omit emails")
			}
		}
	}
}

// testNegativeCount checks that a negative count behaves as 0 (RFC 7644 §3.4.2.4).
func testNegativeCount(t *testing.T, cfg SuiteConfig) {
	t.Helper()
	if id, _ := createUser(t, cfg, uniqueSuffix(t, "")); id == "" {
		return
	}
	_, list := getResource(t, cfg, "/Users?count=-1")
	if items, _ := list[resourcesAttr].([]interface{}); len(items) != 0 {
		t.Errorf("count=-1 must return no resources, got %d", len(items))
	}
	if total, _ := list[totalResultsAttr].(float64); total < 1 {
		t.Errorf("count=-1 must still report totalResults, got %v", list[totalResultsAttr])
	}
}

// testCaseExactFilter checks that filters honour caseExact (RFC 7644 §3.4.2.2):
// id is caseExact, userName is not.
func testCaseExactFilter(t *testing.T, cfg SuiteConfig) {
	t.Helper()
	id, user := createUser(t, cfg, uniqueSuffix(t, ""))
	if id == "" {
		return
	}
	if strings.ToUpper(id) != id {
		q := url.QueryEscape(fmt.Sprintf(`id eq "%s"`, strings.ToUpper(id)))
		_, list := getResource(t, cfg, "/Users?filter="+q)
		if total, _ := list[totalResultsAttr].(float64); total != 0 {
			t.Errorf("id is caseExact: filtering on a different case matched %v resources", total)
		}
	}

	userName := user[userNameAttr].(string)
	q := url.QueryEscape(fmt.Sprintf(`userName eq "%s"`, strings.ToUpper(userName)))
	_, list := getResource(t, cfg, "/Users?filter="+q)
	if total, _ := list[totalResultsAttr].(float64); total != 1 {
		t.Errorf("userName is not caseExact: expected 1 match for a different case, got %v", total)
	}
}

// testUserGroups checks the derived User.groups attribute and that deleting a
// user removes it from group members (RFC 7643 §4.1.2).
func testUserGroups(t *testing.T, cfg SuiteConfig) {
	t.Helper()
	userID, _ := createUser(t, cfg, uniqueSuffix(t, ""))
	if userID == "" {
		return
	}
	group := NewTestGroup(uniqueSuffix(t, ""))
	group["members"] = []interface{}{map[string]interface{}{valueAttr: userID}}
	groupID, _, _ := mustCreate(t, cfg, "/Groups", group)

	_, user := getResource(t, cfg, "/Users/"+userID)
	groups, _ := user["groups"].([]interface{})
	found := false
	for _, g := range groups {
		if m, ok := g.(map[string]interface{}); ok && m[valueAttr] == groupID {
			found = true
		}
	}
	if !found {
		t.Errorf("User.groups does not list group %s: %v", groupID, user["groups"])
	}

	drainAndClose(doRequest(t, cfg, http.MethodDelete, "/Users/"+userID, nil))
	_, after := getResource(t, cfg, "/Groups/"+groupID)
	if members, _ := after["members"].([]interface{}); len(members) != 0 {
		t.Errorf("deleted user must be removed from group members, got %v", members)
	}
}

// testBulkIDResolution checks bulkId references, including forward references
// (RFC 7644 §3.7.2).
func testBulkIDResolution(t *testing.T, cfg SuiteConfig) {
	t.Helper()
	if cfg.SkipBulk {
		t.Skip("Bulk skipped by configuration")
	}
	suffix := uniqueSuffix(t, "")
	body := map[string]interface{}{
		schemasAttr: []interface{}{bulkSchemaURI},
		operationsAttr: []interface{}{
			map[string]interface{}{
				"method": "POST", pathAttr: "/Groups", "bulkId": "g1",
				"data": map[string]interface{}{
					schemasAttr: []interface{}{groupSchemaURI}, displayNameAttr: "Bulk " + suffix,
					"members": []interface{}{map[string]interface{}{valueAttr: "bulkId:u1"}},
				},
			},
			map[string]interface{}{
				"method": "POST", pathAttr: "/Users", "bulkId": "u1", "data": NewTestUser(suffix),
			},
		},
	}
	resp := doRequest(t, cfg, http.MethodPost, "/Bulk", body)
	var out map[string]interface{}
	mustDecodeJSON(t, resp, &out)
	ops, _ := out[operationsAttr].([]interface{})
	if resp.StatusCode != http.StatusOK || len(ops) != 2 {
		t.Fatalf("bulk: status %d, %d operations (%v)", resp.StatusCode, len(ops), out)
	}
	for _, o := range ops {
		op := o.(map[string]interface{})
		if loc, _ := op["location"].(string); loc != "" {
			path := strings.TrimPrefix(loc, cfg.BaseURL)
			t.Cleanup(func() { drainAndClose(doRequest(t, cfg, http.MethodDelete, path, nil)) })
		}
	}

	var userID, memberValue string
	for _, o := range ops {
		op := o.(map[string]interface{})
		if op["status"] != "201" {
			t.Errorf("bulk operation %v: status %v, want 201 (%v)", op["bulkId"], op["status"], op["response"])
			continue
		}
		res, _ := op["response"].(map[string]interface{})
		switch op["bulkId"] {
		case "u1":
			userID, _ = res["id"].(string)
		case "g1":
			if members, _ := res["members"].([]interface{}); len(members) == 1 {
				memberValue, _ = members[0].(map[string]interface{})[valueAttr].(string)
			}
		}
	}
	if userID == "" || memberValue != userID {
		t.Errorf("bulkId reference not resolved: member value %q, user id %q", memberValue, userID)
	}
}

// testDiscoveryConformance checks discovery meta, authenticationSchemes, the
// 403 on filtered discovery requests and the 501 on /Me.
func testDiscoveryConformance(t *testing.T, cfg SuiteConfig) {
	t.Helper()

	_, spc := getResource(t, cfg, "/ServiceProviderConfig")
	if _, ok := spc["authenticationSchemes"].([]interface{}); !ok {
		t.Errorf("authenticationSchemes must be an array, got %T", spc["authenticationSchemes"])
	}
	if meta, _ := spc[metaAttr].(map[string]interface{}); meta["resourceType"] != "ServiceProviderConfig" {
		t.Errorf("ServiceProviderConfig meta.resourceType = %v", meta["resourceType"])
	}

	for _, endpoint := range []struct{ path, resourceType string }{{"/Schemas", "Schema"}, {"/ResourceTypes", "ResourceType"}} {
		_, list := getResource(t, cfg, endpoint.path)
		items, _ := list[resourcesAttr].([]interface{})
		for _, item := range items {
			m, _ := item.(map[string]interface{})
			if meta, _ := m[metaAttr].(map[string]interface{}); meta["resourceType"] != endpoint.resourceType || meta["location"] == nil {
				t.Errorf("%s entry %v is missing meta.resourceType/location", endpoint.path, m["id"])
			}
		}
		expectStatus(t, doRequest(t, cfg, http.MethodGet, endpoint.path+"?filter="+url.QueryEscape(`name eq "x"`), nil), http.StatusForbidden, "")
	}

	expectStatus(t, doRequest(t, cfg, http.MethodGet, "/Me", nil), http.StatusNotImplemented, "")
}
