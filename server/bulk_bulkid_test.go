package server_test

import (
	"net/http"
	"strings"
	"testing"
)

const bulkSchema = `"schemas":["urn:ietf:params:scim:api:messages:2.0:BulkRequest"]`

func runBulk(t *testing.T, ops string, extra string) []map[string]interface{} {
	t.Helper()
	s := newTestServer(t)
	resp := doRequest(t, s, http.MethodPost, "/Bulk", `{`+bulkSchema+extra+`,"Operations":[`+ops+`]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bulk status %d: %s", resp.StatusCode, readBody(t, resp))
	}
	var m struct {
		Operations []map[string]interface{} `json:"Operations"`
	}
	decodeJSON(t, resp, &m)
	return m.Operations
}

func bulkResp(op map[string]interface{}) map[string]interface{} {
	r, _ := op["response"].(map[string]interface{})
	return r
}

func TestBulk_BulkIDReferenceInData(t *testing.T) {
	ops := runBulk(t, `
		{"method":"POST","path":"/Users","bulkId":"u1","data":{"userName":"carol"}},
		{"method":"POST","path":"/Groups","bulkId":"g1","data":{"displayName":"G","members":[{"value":"bulkId:u1"}]}}`, "")
	if ops[0]["status"] != "201" || ops[1]["status"] != "201" {
		t.Fatalf("statuses = %v %v", ops[0]["status"], ops[1]["status"])
	}
	uid := bulkResp(ops[0])["id"].(string)
	members := bulkResp(ops[1])["members"].([]interface{})
	if got := members[0].(map[string]interface{})["value"]; got != uid {
		t.Errorf("member value = %v, want created user id %s", got, uid)
	}
}

func TestBulk_BulkIDForwardReferenceAndPath(t *testing.T) {
	// The group is listed first and the PUT targets a user created later.
	ops := runBulk(t, `
		{"method":"POST","path":"/Groups","bulkId":"g1","data":{"displayName":"G","members":[{"value":"bulkId:u1"}]}},
		{"method":"POST","path":"/Users","bulkId":"u1","data":{"userName":"dave"}},
		{"method":"PUT","path":"/Users/bulkId:u1","bulkId":"put1","data":{"userName":"dave2"}}`, "")
	if len(ops) != 3 {
		t.Fatalf("got %d results, want 3 in request order", len(ops))
	}
	if ops[0]["bulkId"] != "g1" || ops[1]["bulkId"] != "u1" || ops[2]["bulkId"] != "put1" {
		t.Errorf("results not in request order: %v", ops)
	}
	for i, op := range ops {
		if op["status"] != "201" && op["status"] != "200" {
			t.Errorf("op %d status %v: %v", i, op["status"], op["response"])
		}
	}
	uid := bulkResp(ops[1])["id"].(string)
	if !strings.HasSuffix(ops[2]["location"].(string), "/Users/"+uid) {
		t.Errorf("PUT location = %v, want .../Users/%s", ops[2]["location"], uid)
	}
	if bulkResp(ops[2])["userName"] != "dave2" {
		t.Errorf("PUT response = %v", bulkResp(ops[2]))
	}
}

func TestBulk_UnknownBulkID(t *testing.T) {
	ops := runBulk(t, `{"method":"POST","path":"/Groups","bulkId":"g1","data":{"displayName":"G","members":[{"value":"bulkId:nope"}]}}`, "")
	if ops[0]["status"] != "400" {
		t.Errorf("status = %v, want 400", ops[0]["status"])
	}
}

func TestBulk_CircularBulkIDReference(t *testing.T) {
	ops := runBulk(t, `
		{"method":"POST","path":"/Groups","bulkId":"a","data":{"displayName":"A","members":[{"value":"bulkId:b"}]}},
		{"method":"POST","path":"/Groups","bulkId":"b","data":{"displayName":"B","members":[{"value":"bulkId:a"}]}},
		{"method":"POST","path":"/Users","bulkId":"u","data":{"userName":"erin"}}`, "")
	if ops[0]["status"] != "409" || ops[1]["status"] != "409" {
		t.Errorf("circular ops status = %v, %v, want 409", ops[0]["status"], ops[1]["status"])
	}
	if ops[2]["status"] != "201" {
		t.Errorf("independent op status = %v, want 201", ops[2]["status"])
	}
}

func TestBulk_ReferenceToFailedOperation(t *testing.T) {
	ops := runBulk(t, `
		{"method":"POST","path":"/Users","bulkId":"u1","data":{"userName":"frank"}},
		{"method":"POST","path":"/Users","bulkId":"u2","data":{"userName":"frank"}},
		{"method":"POST","path":"/Groups","bulkId":"g1","data":{"displayName":"G","members":[{"value":"bulkId:u2"}]}}`, "")
	if ops[1]["status"] != "409" {
		t.Fatalf("duplicate user status = %v, want 409", ops[1]["status"])
	}
	if ops[2]["status"] != "409" {
		t.Errorf("dependent op status = %v, want 409", ops[2]["status"])
	}
}

func TestBulk_PlainStringsAreNotReferences(t *testing.T) {
	ops := runBulk(t, `{"method":"POST","path":"/Users","bulkId":"u1","data":{"userName":"gina","displayName":"see notes bulkId:foo"}}`, "")
	if ops[0]["status"] != "201" {
		t.Errorf("status = %v: %v", ops[0]["status"], ops[0]["response"])
	}
}
