package server_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func totalResults(t *testing.T, resp *http.Response) int {
	t.Helper()
	var got struct {
		TotalResults int `json:"totalResults"`
	}
	decodeJSON(t, resp, &got)
	return got.TotalResults
}

func TestList_FilterHonoursCaseExact(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodPost, "/Users", `{"userName":"alice"}`)
	var created map[string]interface{}
	decodeJSON(t, resp, &created)
	id := created["id"].(string)

	upper := strings.ToUpper(id)
	resp = doRequest(t, s, http.MethodGet, "/Users?filter="+url.QueryEscape(`id eq "`+upper+`"`), "")
	if n := totalResults(t, resp); n != 0 {
		t.Errorf("id (caseExact) with wrong case matched %d resources, want 0", n)
	}
	resp = doRequest(t, s, http.MethodGet, "/Users?filter="+url.QueryEscape(`userName eq "ALICE"`), "")
	if n := totalResults(t, resp); n != 1 {
		t.Errorf("userName (not caseExact) matched %d resources, want 1", n)
	}
}

func TestList_FilterOrderingOnBooleanRejected(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodGet, "/Users?filter="+url.QueryEscape(`active gt true`), "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("active gt true: status %d, want 400", resp.StatusCode)
	}
}
