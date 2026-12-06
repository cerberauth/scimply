package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/cerberauth/scimply/protocol"
	"github.com/cerberauth/scimply/resource"
)

const (
	schemasKey         = "schemas"
	bulkRequestSchema  = "urn:ietf:params:scim:api:messages:2.0:BulkRequest"
	bulkResponseSchema = "urn:ietf:params:scim:api:messages:2.0:BulkResponse"
)

type bulkResponseOperation struct {
	Method   string      `json:"method"`
	BulkID   string      `json:"bulkId,omitempty"`
	Location string      `json:"location,omitempty"`
	Version  string      `json:"version,omitempty"`
	Status   string      `json:"status"`
	Response interface{} `json:"response,omitempty"`
}

type bulkResponse struct {
	Schemas    []string                `json:"schemas"`
	Operations []bulkResponseOperation `json:"Operations"`
}

func (s *Server) handleBulk(w http.ResponseWriter, r *http.Request) {

	var body map[string]interface{}
	if scimErr := decodeBody(w, r, s.cfg.maxBulkPayload, &body); scimErr != nil {
		scimErr.Write(w)
		return
	}

	bulkReq, err := resource.ParseBulkRequest(body)
	if err != nil {
		protocol.NewSCIMError(http.StatusBadRequest, protocol.ErrTypeInvalidSyntax, "invalid bulk request: "+err.Error()).Write(w)
		return
	}

	if s.cfg.maxBulkOps > 0 && len(bulkReq.Operations) > s.cfg.maxBulkOps {
		protocol.NewSCIMError(http.StatusRequestEntityTooLarge, protocol.ErrTypeTooMany,
			fmt.Sprintf("bulk request exceeds maxOperations limit of %d", s.cfg.maxBulkOps)).Write(w)
		return
	}

	ops := s.executeBulkOps(r, bulkReq)

	resp := &bulkResponse{
		Schemas:    []string{bulkResponseSchema},
		Operations: ops,
	}

	protocol.WriteJSON(w, http.StatusOK, resp)
}

// bulkIDPrefix introduces a reference to the resource created by the POST
// operation with the given bulkId (RFC 7644 §3.7.2).
const bulkIDPrefix = "bulkId:"

// executeBulkOps runs the operations of a bulk request and returns their
// results in request order. Operations are executed in dependency order so a
// bulkId reference can point at an operation that appears later in the request;
// references are replaced by the id of the created resource in both data and
// path. Operations whose references cannot be resolved fail individually.
func (s *Server) executeBulkOps(r *http.Request, req *resource.BulkRequest) []bulkResponseOperation {
	n := len(req.Operations)

	defined := make(map[string]int) // bulkId -> index of the POST that creates it
	for i, op := range req.Operations {
		if op.BulkID != "" && op.Method == resource.BulkMethodPost {
			if _, dup := defined[op.BulkID]; !dup {
				defined[op.BulkID] = i
			}
		}
	}

	refs := make([][]string, n)
	for i, op := range req.Operations {
		refs[i] = bulkReferences(op)
	}

	results := make([]*bulkResponseOperation, n)
	resolved := make(map[string]string) // bulkId -> created resource id
	failed := make(map[string]bool)     // bulkIds whose POST failed
	done := make([]bool, n)
	executed := 0
	errorCount := 0

	ready := func(i int) bool {
		for _, ref := range refs[i] {
			if j, ok := defined[ref]; ok && j != i && !done[j] {
				return false
			}
		}
		return true
	}

	stop := false
	for executed < n && !stop {
		next := -1
		for i := 0; i < n; i++ {
			if !done[i] && ready(i) {
				next = i
				break
			}
		}
		if next == -1 {
			break // only circular references remain
		}
		done[next] = true
		executed++

		op := req.Operations[next]
		var result bulkResponseOperation
		if errRes := s.resolveBulkReferences(&op, refs[next], defined, resolved, failed); errRes != nil {
			result = *errRes
			result.Method = string(op.Method)
			result.BulkID = op.BulkID
		} else {
			result = s.executeBulkOp(r, op)
		}
		results[next] = &result

		statusCode := 0
		_, _ = fmt.Sscanf(result.Status, "%d", &statusCode)
		if statusCode >= 300 {
			errorCount++
			if op.BulkID != "" && op.Method == resource.BulkMethodPost {
				failed[op.BulkID] = true
			}
		} else if op.BulkID != "" && op.Method == resource.BulkMethodPost {
			if id := createdResourceID(result); id != "" {
				resolved[op.BulkID] = id
			}
		}

		// FailOnErrors is the RFC 7644 §3.7 threshold: stop processing once
		// this many operations have failed.
		if req.FailOnErrors > 0 && errorCount >= req.FailOnErrors {
			stop = true
		}
	}

	if !stop {
		// Operations left over depend on each other in a cycle.
		for i := 0; i < n; i++ {
			if !done[i] {
				op := req.Operations[i]
				results[i] = &bulkResponseOperation{
					Method: string(op.Method),
					BulkID: op.BulkID,
					Status: "409",
					Response: errorMap(http.StatusConflict, protocol.ErrTypeInvalidValue,
						"circular bulkId reference cannot be resolved"),
				}
			}
		}
	}

	ops := make([]bulkResponseOperation, 0, n)
	for _, res := range results {
		if res != nil {
			ops = append(ops, *res)
		}
	}
	return ops
}

// resolveBulkReferences substitutes bulkId references in op's path and data. It
// returns an error result when a reference is unknown or points at an
// operation that failed.
func (s *Server) resolveBulkReferences(op *resource.BulkOperation, refs []string, defined map[string]int, resolved map[string]string, failed map[string]bool) *bulkResponseOperation {
	if len(refs) == 0 {
		return nil
	}
	for _, ref := range refs {
		if _, ok := defined[ref]; !ok {
			return &bulkResponseOperation{
				Status:   "400",
				Response: errorMap(http.StatusBadRequest, protocol.ErrTypeInvalidValue, "unknown bulkId reference: "+ref),
			}
		}
		if _, ok := resolved[ref]; !ok {
			detail := "bulkId reference could not be resolved: " + ref
			if failed[ref] {
				detail = "referenced bulkId operation failed: " + ref
			}
			return &bulkResponseOperation{
				Status:   "409",
				Response: errorMap(http.StatusConflict, protocol.ErrTypeInvalidValue, detail),
			}
		}
	}
	op.Path = substituteBulkID(op.Path, resolved)
	op.Data = substituteBulkIDs(op.Data, resolved)
	return nil
}

// bulkReferences returns the bulkIds referenced by an operation's path and data.
func bulkReferences(op resource.BulkOperation) []string {
	seen := map[string]bool{}
	var out []string
	add := func(str string) {
		if id, ok := bulkRefID(str); ok && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	add(op.Path)
	var walk func(v interface{})
	walk = func(v interface{}) {
		switch val := v.(type) {
		case string:
			add(val)
		case map[string]interface{}:
			for _, item := range val {
				walk(item)
			}
		case []interface{}:
			for _, item := range val {
				walk(item)
			}
		}
	}
	walk(op.Data)
	return out
}

// bulkRefID extracts the bulkId from a string that is a reference: either
// "bulkId:xyz", or a path or URL whose last segment is "bulkId:xyz" (for
// example a "$ref" of "/Users/bulkId:xyz"). Other strings are left alone.
func bulkRefID(str string) (string, bool) {
	if strings.HasPrefix(str, bulkIDPrefix) {
		return strings.TrimPrefix(str, bulkIDPrefix), len(str) > len(bulkIDPrefix)
	}
	if !strings.HasPrefix(str, "/") && !strings.HasPrefix(str, "http://") && !strings.HasPrefix(str, "https://") {
		return "", false
	}
	last := str[strings.LastIndex(str, "/")+1:]
	if strings.HasPrefix(last, bulkIDPrefix) && len(last) > len(bulkIDPrefix) {
		return last[len(bulkIDPrefix):], true
	}
	return "", false
}

func substituteBulkID(str string, resolved map[string]string) string {
	id, ok := bulkRefID(str)
	if !ok {
		return str
	}
	if real, ok := resolved[id]; ok {
		return str[:len(str)-len(bulkIDPrefix)-len(id)] + real
	}
	return str
}

func substituteBulkIDs(v interface{}, resolved map[string]string) interface{} {
	switch val := v.(type) {
	case string:
		return substituteBulkID(val, resolved)
	case map[string]interface{}:
		out := make(map[string]interface{}, len(val))
		for k, item := range val {
			out[k] = substituteBulkIDs(item, resolved)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(val))
		for i, item := range val {
			out[i] = substituteBulkIDs(item, resolved)
		}
		return out
	}
	return v
}

// createdResourceID returns the id of the resource created by a successful POST
// bulk operation, from its response body or, failing that, its location.
func createdResourceID(result bulkResponseOperation) string {
	if m, ok := result.Response.(map[string]interface{}); ok {
		if id, ok := m["id"].(string); ok && id != "" {
			return id
		}
	}
	if result.Location != "" {
		return result.Location[strings.LastIndex(result.Location, "/")+1:]
	}
	return ""
}

// executeBulkOp executes a single bulk operation by constructing a real
// http.Request and dispatching it through the server's own router via an
// httptest.ResponseRecorder. This approach reuses all existing handler logic
// (auth, validation, routing) without code duplication.
//
// Key details:
//   - Headers and TLS state are cloned from the original request so that
//     authentication middleware sees the same credentials.
//   - The operation body (op.Data) is re-marshalled to JSON to form the request
//     body, and Content-Type is forced to the SCIM media type.
//   - The response recorder captures the status code, Location/ETag headers,
//     and body, which are then included in the bulk response entry.
func (s *Server) executeBulkOp(origReq *http.Request, op resource.BulkOperation) bulkResponseOperation {
	result := bulkResponseOperation{
		Method: string(op.Method),
		BulkID: op.BulkID,
	}

	method := strings.ToUpper(string(op.Method))
	path := op.Path
	if path == "" {
		result.Status = "400"
		result.Response = map[string]interface{}{
			schemasKey: []string{"urn:ietf:params:scim:api:messages:2.0:Error"},
			"status":   "400",
			"detail":   "missing path in bulk operation",
			"scimType": string(protocol.ErrTypeInvalidSyntax),
		}
		return result
	}

	if !s.isBulkResourcePath(path) {
		result.Status = "400"
		result.Response = errorMap(http.StatusBadRequest, protocol.ErrTypeInvalidPath,
			"bulk operation path must target a resource endpoint: "+path)
		return result
	}

	fullPath := s.cfg.basePath + path

	var bodyReader io.Reader
	if op.Data != nil {
		data, err := json.Marshal(op.Data)
		if err != nil {
			result.Status = "400"
			result.Response = errorMap(http.StatusBadRequest, protocol.ErrTypeInvalidSyntax, "cannot marshal bulk op data: "+err.Error())
			return result
		}
		bodyReader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(origReq.Context(), method, fullPath, bodyReader)
	if err != nil {
		result.Status = "400"
		result.Response = errorMap(http.StatusBadRequest, "", "cannot build bulk op request: "+err.Error())
		return result
	}

	// Propagate auth and other headers from the outer request.
	req.Header = origReq.Header.Clone()
	// Preconditions of the outer request do not apply to its operations; an
	// operation carries its own expected version (RFC 7644 §3.7).
	req.Header.Del("If-Match")
	req.Header.Del("If-None-Match")
	if op.Version != "" {
		req.Header.Set("If-Match", op.Version)
	}
	req.Host = origReq.Host
	req.TLS = origReq.TLS
	if op.Data != nil {
		req.Header.Set("Content-Type", protocol.ContentTypeSCIM)
	}
	req.URL.Path = fullPath

	// Dispatch through the normal routing tree and capture the response.
	rr := httptest.NewRecorder()
	s.route(rr, req)

	statusCode := rr.Code
	result.Status = fmt.Sprintf("%d", statusCode)

	if loc := rr.Header().Get("Location"); loc != "" {
		result.Location = loc
	}
	if etag := rr.Header().Get("ETag"); etag != "" {
		result.Version = etag
	}

	if rr.Body.Len() > 0 {
		var respBody interface{}
		if err := json.Unmarshal(rr.Body.Bytes(), &respBody); err == nil {
			result.Response = respBody
		}
	}

	return result
}

func errorMap(status int, scimType protocol.SCIMType, detail string) map[string]interface{} {
	m := map[string]interface{}{
		schemasKey: []string{"urn:ietf:params:scim:api:messages:2.0:Error"},
		"status":   fmt.Sprintf("%d", status),
		"detail":   detail,
	}
	if scimType != "" {
		m["scimType"] = string(scimType)
	}
	return m
}

// isBulkResourcePath reports whether a bulk operation path targets a resource
// type endpoint ("/Users" or "/Users/{id}"). Bulk, discovery and .search
// endpoints are rejected so bulk requests cannot be nested (RFC 7644 §3.7).
func (s *Server) isBulkResourcePath(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) > 2 || parts[0] == "" {
		return false
	}
	if _, ok := s.cfg.registry.ResourceTypeByEndpoint("/" + parts[0]); !ok {
		return false
	}
	if len(parts) == 2 && (parts[1] == "" || strings.HasPrefix(parts[1], ".")) {
		return false
	}
	return true
}
