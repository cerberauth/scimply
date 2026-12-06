package server_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cerberauth/scimply/server"
)

func expectError(t *testing.T, resp *http.Response, status int, scimType string) {
	t.Helper()
	body := readBody(t, resp)
	if resp.StatusCode != status {
		t.Fatalf("status %d, want %d: %s", resp.StatusCode, status, body)
	}
	if scimType != "" && !strings.Contains(body, `"scimType":"`+scimType+`"`) {
		t.Errorf("body %s does not carry scimType %q", body, scimType)
	}
}

func doWithHeaders(t *testing.T, s *server.Server, method, path, body string, headers map[string]string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/scim+json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	s.ServeHTTP(rr, req)
	return rr.Result()
}

func TestETag_GeneratedAndClientVersionIgnored(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodPost, "/Users", `{"userName":"alice","meta":{"version":"evil","location":"x"}}`)
	etag := resp.Header.Get("ETag")
	if etag == "" || strings.Contains(etag, "evil") || !strings.HasPrefix(etag, `W/"`) {
		t.Fatalf("ETag = %q, want a generated weak tag", etag)
	}
	var m map[string]interface{}
	decodeJSON(t, resp, &m)
	meta := m["meta"].(map[string]interface{})
	if `W/"`+meta["version"].(string)+`"` != etag {
		t.Errorf("meta.version %v does not match ETag %s", meta["version"], etag)
	}
	if meta["location"] == "x" {
		t.Error("client-supplied meta.location must be ignored")
	}

	id := m["id"].(string)
	got := doRequest(t, s, http.MethodGet, "/Users/"+id, "")
	if got.Header.Get("ETag") != etag {
		t.Errorf("GET ETag = %q, want %q", got.Header.Get("ETag"), etag)
	}

	resp = doRequest(t, s, http.MethodPatch, "/Users/"+id,
		`{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"displayName","value":"A"}]}`)
	if resp.Header.Get("ETag") == etag || resp.Header.Get("ETag") == "" {
		t.Errorf("ETag must change after a write, got %q (was %q)", resp.Header.Get("ETag"), etag)
	}
}

func TestETag_IfMatch(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodPost, "/Users", `{"userName":"alice"}`)
	etag := resp.Header.Get("ETag")
	var m map[string]interface{}
	decodeJSON(t, resp, &m)
	path := "/Users/" + m["id"].(string)

	patchBody := `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"displayName","value":"A"}]}`
	stale := map[string]string{"If-Match": `W/"nope"`}

	expectError(t, doWithHeaders(t, s, http.MethodPut, path, `{"userName":"bob"}`, stale), 412, "")
	expectError(t, doWithHeaders(t, s, http.MethodPatch, path, patchBody, stale), 412, "")
	expectError(t, doWithHeaders(t, s, http.MethodDelete, path, "", stale), 412, "")

	resp = doRequest(t, s, http.MethodGet, path, "")
	var cur map[string]interface{}
	decodeJSON(t, resp, &cur)
	if cur["userName"] != "alice" {
		t.Errorf("a rejected PUT must not modify the resource, userName = %v", cur["userName"])
	}

	ok := doWithHeaders(t, s, http.MethodPut, path, `{"userName":"bob"}`, map[string]string{"If-Match": etag})
	if ok.StatusCode != http.StatusOK {
		t.Fatalf("PUT with matching If-Match: %d %s", ok.StatusCode, readBody(t, ok))
	}
	// The old tag is stale now.
	expectError(t, doWithHeaders(t, s, http.MethodPatch, path, patchBody, map[string]string{"If-Match": etag}), 412, "")

	newTag := ok.Header.Get("ETag")
	if resp := doWithHeaders(t, s, http.MethodDelete, path, "", map[string]string{"If-Match": "*, " + newTag}); resp.StatusCode != http.StatusNoContent {
		t.Errorf("DELETE with matching If-Match: %d", resp.StatusCode)
	}
}

func TestETag_IfNoneMatch(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodPost, "/Users", `{"userName":"alice"}`)
	etag := resp.Header.Get("ETag")
	var m map[string]interface{}
	decodeJSON(t, resp, &m)
	path := "/Users/" + m["id"].(string)

	got := doWithHeaders(t, s, http.MethodGet, path, "", map[string]string{"If-None-Match": etag})
	if got.StatusCode != http.StatusNotModified {
		t.Errorf("matching If-None-Match: status %d, want 304", got.StatusCode)
	}
	got = doWithHeaders(t, s, http.MethodGet, path, "", map[string]string{"If-None-Match": `W/"other"`})
	if got.StatusCode != http.StatusOK {
		t.Errorf("non-matching If-None-Match: status %d, want 200", got.StatusCode)
	}
}

func TestETag_BulkOperationVersion(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodPost, "/Users", `{"userName":"alice"}`)
	etag := resp.Header.Get("ETag")
	var m map[string]interface{}
	decodeJSON(t, resp, &m)
	path := "/Users/" + m["id"].(string)

	bulk := func(version string) string {
		body := `{"schemas":["urn:ietf:params:scim:api:messages:2.0:BulkRequest"],"Operations":[{"method":"PUT","path":"` + path +
			`","version":"` + strings.ReplaceAll(version, `"`, `\"`) + `","data":{"userName":"bob"}}]}`
		resp := doRequest(t, s, http.MethodPost, "/Bulk", body)
		var out struct {
			Operations []map[string]interface{} `json:"Operations"`
		}
		decodeJSON(t, resp, &out)
		return out.Operations[0]["status"].(string)
	}
	if st := bulk(`W/"stale"`); st != "412" {
		t.Errorf("stale bulk version: status %s, want 412", st)
	}
	if st := bulk(etag); st != "200" {
		t.Errorf("matching bulk version: status %s, want 200", st)
	}
}

func TestETag_OuterIfMatchNotAppliedToBulkOps(t *testing.T) {
	s := newTestServer(t)
	body := `{"schemas":["urn:ietf:params:scim:api:messages:2.0:BulkRequest"],"Operations":[{"method":"POST","path":"/Users","bulkId":"u","data":{"userName":"alice"}}]}`
	resp := doWithHeaders(t, s, http.MethodPost, "/Bulk", body, map[string]string{"If-Match": `W/"x"`})
	var out struct {
		Operations []map[string]interface{} `json:"Operations"`
	}
	decodeJSON(t, resp, &out)
	if out.Operations[0]["status"] != "201" {
		t.Errorf("op status = %v, want 201", out.Operations[0]["status"])
	}
}

func TestETag_ConcurrentIfMatchOnlyOneWins(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodPost, "/Users", `{"userName":"alice"}`)
	etag := resp.Header.Get("ETag")
	var m map[string]interface{}
	decodeJSON(t, resp, &m)
	path := "/Users/" + m["id"].(string)

	const writers = 8
	statuses := make(chan int, writers)
	for i := 0; i < writers; i++ {
		go func() {
			r := doWithHeaders(t, s, http.MethodPut, path, `{"userName":"alice","displayName":"w"}`, map[string]string{"If-Match": etag})
			statuses <- r.StatusCode
		}()
	}
	wins := 0
	for i := 0; i < writers; i++ {
		if <-statuses == http.StatusOK {
			wins++
		}
	}
	// Writes that share an identical body produce the same content version, so
	// only the first write changes the tag; the rest must be rejected.
	if wins != 1 {
		t.Errorf("%d concurrent writers succeeded with the same If-Match, want exactly 1", wins)
	}
}
