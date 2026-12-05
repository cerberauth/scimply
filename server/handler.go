package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/cerberauth/scimply/audit"
	"github.com/cerberauth/scimply/protocol"
	"github.com/cerberauth/scimply/resource"
	"github.com/cerberauth/scimply/store"
)

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request, resourceType string) {
	trace.SpanFromContext(r.Context()).SetAttributes(
		attribute.String("scim.resource_type", resourceType),
		attribute.String("scim.operation", "create"),
	)
	var body map[string]interface{}
	if scimErr := decodeBody(w, r, s.cfg.maxBodySize, &body); scimErr != nil {
		scimErr.Write(w)
		return
	}

	res := resource.FromMap(body)
	res.Meta.Version, res.Meta.Location = "", ""
	stripReadOnlyGroups(resourceType, res.Attributes)
	if rt, ok := s.cfg.registry.ResourceTypeByName(resourceType); ok {
		if scimErr := s.prepareInput(rt, res); scimErr != nil {
			s.logAudit(r, audit.OperationCreate, resourceType, "", httpStatus(scimErr))
			scimErr.Write(w)
			return
		}
	}
	if err := s.hashPasswordAttr(r.Context(), res.Attributes); err != nil {
		s.logAudit(r, audit.OperationCreate, resourceType, "", http.StatusInternalServerError)
		protocol.NewSCIMError(http.StatusInternalServerError, "", "failed to process password").Write(w)
		return
	}

	created, err := s.cfg.store.Create(r.Context(), resourceType, res)
	if err != nil {
		scimErr := protocol.ErrorFromStoreError(err)
		s.logAudit(r, audit.OperationCreate, resourceType, "", httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	stampVersion(created)
	location := s.resourceLocation(r, resourceType, created.ID)
	if location != "" {
		created.Meta.Location = location
	}

	if scimErr := s.prepareForResponse(r.Context(), r, resourceType, created); scimErr != nil {
		s.logAudit(r, audit.OperationCreate, resourceType, created.ID, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	etag := etagFromVersion(created.Meta.Version)
	s.logAudit(r, audit.OperationCreate, resourceType, created.ID, http.StatusCreated)
	attrs, excluded := queryProjection(r)
	protocol.WriteCreated(w, r, s.projectResource(resourceType, created, attrs, excluded), location, etag)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request, resourceType, id string) {
	trace.SpanFromContext(r.Context()).SetAttributes(
		attribute.String("scim.resource_type", resourceType),
		attribute.String("scim.operation", "read"),
		attribute.String("scim.resource_id", id),
	)
	res, err := s.cfg.store.Get(r.Context(), resourceType, id)
	if err != nil {
		scimErr := protocol.ErrorFromStoreError(err)
		s.logAudit(r, audit.OperationRead, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	stampVersion(res)
	location := s.resourceLocation(r, resourceType, res.ID)
	if location != "" {
		res.Meta.Location = location
	}

	if scimErr := s.prepareForResponse(r.Context(), r, resourceType, res); scimErr != nil {
		s.logAudit(r, audit.OperationRead, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	etag := etagFromVersion(res.Meta.Version)
	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatches(inm, res.Meta.Version) {
		// RFC 7644 §3.14: unchanged resource -> 304 Not Modified.
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		s.logAudit(r, audit.OperationRead, resourceType, id, http.StatusNotModified)
		return
	}
	s.logAudit(r, audit.OperationRead, resourceType, id, http.StatusOK)
	attrs, excluded := queryProjection(r)
	protocol.WriteResource(w, r, s.projectResource(resourceType, res, attrs, excluded), location, etag)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request, resourceType string) {
	trace.SpanFromContext(r.Context()).SetAttributes(
		attribute.String("scim.resource_type", resourceType),
		attribute.String("scim.operation", "list"),
	)
	params := protocol.ParseListParams(r)

	if r.Method == http.MethodPost {
		var sr protocol.SearchRequest
		empty, scimErr := decodeBodyOptional(w, r, s.cfg.maxBodySize, &sr)
		if scimErr == nil && !empty {
			scimErr = sr.Validate()
		}
		if scimErr != nil {
			s.logAudit(r, audit.OperationList, resourceType, "", httpStatus(scimErr))
			scimErr.Write(w)
			return
		}
		sr.Apply(&params)
	}

	if !params.CountSet {
		params.Count = s.cfg.defaultPageSize
	}
	if s.cfg.maxPageSize > 0 && params.Count > s.cfg.maxPageSize {
		params.Count = s.cfg.maxPageSize
	}

	storeParams := store.ListParams{
		SortBy:             params.SortBy,
		StartIndex:         params.StartIndex,
		Count:              params.Count,
		Attributes:         params.Attributes,
		ExcludedAttributes: params.ExcludedAttributes,
		Attrs:              s.cfg.registry.AttrDefs(resourceType),
	}
	if params.SortOrder == "descending" {
		storeParams.SortOrder = store.SortDescending
	}

	if params.Filter != "" {
		filterExpr, err := resource.ParseFilter(params.Filter)
		if err != nil {
			scimErr := protocol.NewSCIMError(http.StatusBadRequest, protocol.ErrTypeInvalidFilter, "invalid filter: "+err.Error())
			s.logAudit(r, audit.OperationList, resourceType, "", http.StatusBadRequest)
			scimErr.Write(w)
			return
		}
		if err := resource.ValidateFilter(filterExpr, storeParams.Attrs); err != nil {
			scimErr := protocol.NewSCIMError(http.StatusBadRequest, protocol.ErrTypeInvalidFilter, "invalid filter: "+err.Error())
			s.logAudit(r, audit.OperationList, resourceType, "", http.StatusBadRequest)
			scimErr.Write(w)
			return
		}
		storeParams.Filter = filterExpr
	}

	result, err := s.cfg.store.List(r.Context(), resourceType, storeParams)
	if err != nil {
		scimErr := protocol.ErrorFromStoreError(err)
		s.logAudit(r, audit.OperationList, resourceType, "", httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	stampVersion(result.Resources...)
	if scimErr := s.prepareForResponse(r.Context(), r, resourceType, result.Resources...); scimErr != nil {
		s.logAudit(r, audit.OperationList, resourceType, "", httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	resources := make([]interface{}, 0, len(result.Resources))
	for _, res := range result.Resources {
		location := s.resourceLocation(r, resourceType, res.ID)
		if location != "" {
			res.Meta.Location = location
		}
		resources = append(resources, s.projectResource(resourceType, res, params.Attributes, params.ExcludedAttributes))
	}

	listResp := protocol.NewListResponse(result.TotalResults, result.StartIndex, result.ItemsPerPage, resources)
	s.logAudit(r, audit.OperationList, resourceType, "", http.StatusOK)
	protocol.WriteJSON(w, http.StatusOK, listResp)
}

func (s *Server) handleReplace(w http.ResponseWriter, r *http.Request, resourceType, id string) {
	trace.SpanFromContext(r.Context()).SetAttributes(
		attribute.String("scim.resource_type", resourceType),
		attribute.String("scim.operation", "replace"),
		attribute.String("scim.resource_id", id),
	)
	defer s.locks.lock(resourceType, id)()
	var body map[string]interface{}
	if scimErr := decodeBody(w, r, s.cfg.maxBodySize, &body); scimErr != nil {
		scimErr.Write(w)
		return
	}

	res := resource.FromMap(body)
	res.Meta.Version, res.Meta.Location = "", ""
	stripReadOnlyGroups(resourceType, res.Attributes)
	if scimErr := s.checkIfMatch(r, resourceType, id); scimErr != nil {
		s.logAudit(r, audit.OperationReplace, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}
	if rt, ok := s.cfg.registry.ResourceTypeByName(resourceType); ok {
		existing, err := s.cfg.store.Get(r.Context(), resourceType, id)
		if err != nil {
			scimErr := protocol.ErrorFromStoreError(err)
			s.logAudit(r, audit.OperationReplace, resourceType, id, httpStatus(scimErr))
			scimErr.Write(w)
			return
		}
		if scimErr := s.prepareReplace(rt, existing, res); scimErr != nil {
			s.logAudit(r, audit.OperationReplace, resourceType, id, httpStatus(scimErr))
			scimErr.Write(w)
			return
		}
	}
	if err := s.hashPasswordAttr(r.Context(), res.Attributes); err != nil {
		s.logAudit(r, audit.OperationReplace, resourceType, id, http.StatusInternalServerError)
		protocol.NewSCIMError(http.StatusInternalServerError, "", "failed to process password").Write(w)
		return
	}

	replaced, err := s.cfg.store.Replace(r.Context(), resourceType, id, res)
	if err != nil {
		scimErr := protocol.ErrorFromStoreError(err)
		s.logAudit(r, audit.OperationReplace, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	stampVersion(replaced)
	location := s.resourceLocation(r, resourceType, replaced.ID)
	if location != "" {
		replaced.Meta.Location = location
	}

	if scimErr := s.prepareForResponse(r.Context(), r, resourceType, replaced); scimErr != nil {
		s.logAudit(r, audit.OperationReplace, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	etag := etagFromVersion(replaced.Meta.Version)
	s.logAudit(r, audit.OperationReplace, resourceType, id, http.StatusOK)
	attrs, excluded := queryProjection(r)
	protocol.WriteResource(w, r, s.projectResource(resourceType, replaced, attrs, excluded), location, etag)
}

func (s *Server) handlePatch(w http.ResponseWriter, r *http.Request, resourceType, id string) {
	trace.SpanFromContext(r.Context()).SetAttributes(
		attribute.String("scim.resource_type", resourceType),
		attribute.String("scim.operation", "patch"),
		attribute.String("scim.resource_id", id),
	)
	defer s.locks.lock(resourceType, id)()
	var body map[string]interface{}
	if scimErr := decodeBody(w, r, s.cfg.maxBodySize, &body); scimErr != nil {
		scimErr.Write(w)
		return
	}

	patchReq, err := resource.ParsePatchRequest(body)
	if err != nil {
		scimErr := protocol.ErrorFromStoreError(err)
		s.logAudit(r, audit.OperationPatch, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	if scimErr := rejectGroupsPatch(resourceType, patchReq.Operations); scimErr != nil {
		s.logAudit(r, audit.OperationPatch, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	if scimErr := s.checkIfMatch(r, resourceType, id); scimErr != nil {
		s.logAudit(r, audit.OperationPatch, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	if rt, ok := s.cfg.registry.ResourceTypeByName(resourceType); ok {
		scimErr := s.checkPatchOps(rt, patchReq.Operations)
		if scimErr == nil {
			existing, err := s.cfg.store.Get(r.Context(), resourceType, id)
			if err != nil {
				scimErr = protocol.ErrorFromStoreError(err)
			} else {
				scimErr = s.validatePatchResult(rt, existing, patchReq.Operations)
			}
		}
		if scimErr != nil {
			s.logAudit(r, audit.OperationPatch, resourceType, id, httpStatus(scimErr))
			scimErr.Write(w)
			return
		}
	}

	if err := s.hashPasswordPatchOps(r.Context(), patchReq.Operations); err != nil {
		s.logAudit(r, audit.OperationPatch, resourceType, id, http.StatusInternalServerError)
		protocol.NewSCIMError(http.StatusInternalServerError, "", "failed to process password").Write(w)
		return
	}

	patched, err := s.cfg.store.Patch(r.Context(), resourceType, id, patchReq.Operations)
	if err != nil {
		scimErr := protocol.ErrorFromStoreError(err)
		s.logAudit(r, audit.OperationPatch, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	stampVersion(patched)
	location := s.resourceLocation(r, resourceType, patched.ID)
	if location != "" {
		patched.Meta.Location = location
	}

	if scimErr := s.prepareForResponse(r.Context(), r, resourceType, patched); scimErr != nil {
		s.logAudit(r, audit.OperationPatch, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	etag := etagFromVersion(patched.Meta.Version)
	s.logAudit(r, audit.OperationPatch, resourceType, id, http.StatusOK)
	attrs, excluded := queryProjection(r)
	protocol.WriteResource(w, r, s.projectResource(resourceType, patched, attrs, excluded), location, etag)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request, resourceType, id string) {
	trace.SpanFromContext(r.Context()).SetAttributes(
		attribute.String("scim.resource_type", resourceType),
		attribute.String("scim.operation", "delete"),
		attribute.String("scim.resource_id", id),
	)
	defer s.locks.lock(resourceType, id)()
	if scimErr := s.checkIfMatch(r, resourceType, id); scimErr != nil {
		s.logAudit(r, audit.OperationDelete, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}
	err := s.cfg.store.Delete(r.Context(), resourceType, id)
	if err != nil {
		scimErr := protocol.ErrorFromStoreError(err)
		s.logAudit(r, audit.OperationDelete, resourceType, id, httpStatus(scimErr))
		scimErr.Write(w)
		return
	}

	if strings.EqualFold(resourceType, userResourceType) || strings.EqualFold(resourceType, groupResourceType) {
		s.removeFromGroups(r.Context(), id)
	}

	s.logAudit(r, audit.OperationDelete, resourceType, id, http.StatusNoContent)
	protocol.WriteNoContent(w)
}

func (s *Server) logAudit(r *http.Request, op audit.Operation, resourceType, resourceID string, statusCode int) {
	event := audit.Event{
		Timestamp:    time.Now().UTC(),
		Operation:    op,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		StatusCode:   statusCode,
		RequestID:    r.Header.Get("X-Request-ID"),
	}
	_ = s.cfg.auditLogger.Log(r.Context(), event)
	s.cfg.opsCounter.Add(r.Context(), 1, metric.WithAttributes(
		attribute.String("scim.operation", string(op)),
		attribute.String("scim.resource_type", resourceType),
		attribute.Int("http.response.status_code", statusCode),
	))
}

func httpStatus(e *protocol.SCIMError) int {
	if e == nil {
		return http.StatusOK
	}
	code := http.StatusInternalServerError
	_, _ = fmt.Sscanf(e.Status, "%d", &code)
	return code
}

// decodeBody decodes a JSON request body, rejecting bodies larger than limit
// with 413 Payload Too Large (RFC 7644 §3.7.4).
func decodeBody(w http.ResponseWriter, r *http.Request, limit int64, dest interface{}) *protocol.SCIMError {
	empty, scimErr := decodeBodyOptional(w, r, limit, dest)
	if empty {
		return protocol.NewSCIMError(http.StatusBadRequest, protocol.ErrTypeInvalidSyntax, "invalid JSON body: "+io.EOF.Error())
	}
	return scimErr
}

// decodeBodyOptional is like decodeBody but reports an empty body (no JSON at
// all) separately instead of failing, for endpoints where the body is optional.
func decodeBodyOptional(w http.ResponseWriter, r *http.Request, limit int64, dest interface{}) (empty bool, scimErr *protocol.SCIMError) {
	if limit > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, limit)
	}
	if err := json.NewDecoder(r.Body).Decode(dest); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return false, protocol.NewSCIMError(http.StatusRequestEntityTooLarge, "",
				fmt.Sprintf("request body exceeds maximum size of %d bytes", maxErr.Limit))
		}
		if errors.Is(err, io.EOF) {
			return true, nil
		}
		return false, protocol.NewSCIMError(http.StatusBadRequest, protocol.ErrTypeInvalidSyntax, "invalid JSON body: "+err.Error())
	}
	return false, nil
}
