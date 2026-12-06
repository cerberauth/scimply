package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash/fnv"
	"net/http"
	"strings"
	"sync"

	"github.com/cerberauth/scimply/protocol"
	"github.com/cerberauth/scimply/resource"
)

const lockStripes = 256

// resourceLocks serializes write operations on the same resource within one
// server, so that an If-Match check and the write it guards happen atomically
// (RFC 7644 §3.14). Locks are striped by hash of "type/id".
type resourceLocks struct {
	stripes [lockStripes]sync.Mutex
}

func (l *resourceLocks) lock(resourceType, id string) (unlock func()) {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(resourceType) + "/" + id))
	m := &l.stripes[h.Sum32()%lockStripes]
	m.Lock()
	return m.Unlock
}

// resourceVersion derives meta.version from the content of a resource: a hash
// of its representation, excluding the version and location themselves. It
// changes whenever the resource changes, whatever store holds it.
func resourceVersion(res *resource.Resource) string {
	m := res.ToMap()
	if meta, ok := m["meta"].(map[string]interface{}); ok {
		delete(meta, "version")
		delete(meta, "location")
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// stampVersion sets meta.version on resources returned by the store. Any
// version the client supplied or the store persisted is replaced: meta is
// readOnly (RFC 7643 §3.1).
func stampVersion(resources ...*resource.Resource) {
	for _, res := range resources {
		if res != nil {
			res.Meta.Version = resourceVersion(res)
		}
	}
}

// entityTags parses an If-Match / If-None-Match header value into the opaque
// tags it lists, ignoring the weakness indicator. star reports a "*" value.
func entityTags(header string) (tags []string, star bool) {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" {
			return nil, true
		}
		part = strings.TrimPrefix(part, "W/")
		part = strings.Trim(part, `"`)
		if part != "" {
			tags = append(tags, part)
		}
	}
	return tags, false
}

func etagMatches(header, version string) bool {
	tags, star := entityTags(header)
	if star {
		return true
	}
	for _, t := range tags {
		if t == version {
			return true
		}
	}
	return false
}

// checkIfMatch enforces the If-Match precondition against the stored resource:
// a mismatch is 412 Precondition Failed (RFC 7644 §3.14). A missing resource
// is left to the write itself, which reports 404.
func (s *Server) checkIfMatch(r *http.Request, resourceType, id string) *protocol.SCIMError {
	header := r.Header.Get("If-Match")
	if header == "" {
		return nil
	}
	current, err := s.cfg.store.Get(r.Context(), resourceType, id)
	if err != nil {
		return protocol.ErrorFromStoreError(err)
	}
	if !etagMatches(header, resourceVersion(current)) {
		return protocol.NewSCIMError(http.StatusPreconditionFailed, "",
			"resource version does not match the If-Match precondition")
	}
	return nil
}
