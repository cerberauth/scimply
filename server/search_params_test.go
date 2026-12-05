package server_test

import (
	"net/http"
	"testing"
)

type listBody struct {
	TotalResults int                      `json:"totalResults"`
	ItemsPerPage int                      `json:"itemsPerPage"`
	Resources    []map[string]interface{} `json:"Resources"`
}

func TestList_NegativeCountReturnsNoResources(t *testing.T) {
	s := newTestServer(t)
	for _, n := range []string{"a", "b", "c"} {
		doRequest(t, s, http.MethodPost, "/Users", `{"userName":"`+n+`"}`)
	}

	resp := doRequest(t, s, http.MethodGet, "/Users?count=-1", "")
	var got listBody
	decodeJSON(t, resp, &got)
	if got.TotalResults != 3 || len(got.Resources) != 0 || got.ItemsPerPage != 0 {
		t.Errorf("count=-1: total=%d items=%d resources=%d, want 3/0/0", got.TotalResults, got.ItemsPerPage, len(got.Resources))
	}
}

func TestSearch_InvalidJSON(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodPost, "/Users/.search", `{not json`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid JSON: status %d, want 400", resp.StatusCode)
	}
}

func TestSearch_WrongSchema(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodPost, "/Users/.search", `{"schemas":["urn:example:other"]}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("wrong schemas: status %d, want 400", resp.StatusCode)
	}
}

func TestSearch_EmptyBodyAllowed(t *testing.T) {
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodPost, "/Users/.search", "")
	if resp.StatusCode != http.StatusOK {
		t.Errorf("empty body: status %d, want 200", resp.StatusCode)
	}
}

func TestSearch_CountZeroInBody(t *testing.T) {
	s := newTestServer(t)
	doRequest(t, s, http.MethodPost, "/Users", `{"userName":"a"}`)
	doRequest(t, s, http.MethodPost, "/Users", `{"userName":"b"}`)

	resp := doRequest(t, s, http.MethodPost, "/Users/.search", `{"count":0}`)
	var got listBody
	decodeJSON(t, resp, &got)
	if got.TotalResults != 2 || len(got.Resources) != 0 {
		t.Errorf("count=0 in body: total=%d resources=%d, want 2/0", got.TotalResults, len(got.Resources))
	}
}

func TestSearch_AttributesAsArrayAccepted(t *testing.T) {
	s := newTestServer(t)
	doRequest(t, s, http.MethodPost, "/Users", `{"userName":"a"}`)
	resp := doRequest(t, s, http.MethodPost, "/Users/.search", `{"attributes":["userName"],"excludedAttributes":["emails"]}`)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("array attributes: status %d, want 200", resp.StatusCode)
	}
}
