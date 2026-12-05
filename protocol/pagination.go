package protocol

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	scimListResponseSchema = "urn:ietf:params:scim:api:messages:2.0:ListResponse"

	orderDescending = "descending"
	orderAscending  = "ascending"
)

type ListParams struct {
	Filter     string
	SortBy     string
	SortOrder  string
	StartIndex int
	Count      int
	// CountSet reports whether count was explicitly provided, so that an
	// explicit count=0 (totalResults only) is distinguishable from "unset".
	CountSet           bool
	Attributes         []string
	ExcludedAttributes []string
}

func ParseListParams(r *http.Request) ListParams {
	return ParseListParamsFromValues(r.URL.Query())
}

func ParseListParamsFromValues(v url.Values) ListParams {
	params := ListParams{
		StartIndex: 1,
	}

	if filter := v.Get("filter"); filter != "" {
		params.Filter = filter
	}

	if sortBy := v.Get("sortBy"); sortBy != "" {
		params.SortBy = sortBy
	}

	if sortOrder := strings.ToLower(v.Get("sortOrder")); sortOrder == orderDescending {
		params.SortOrder = orderDescending
	} else if sortOrder == orderAscending {
		params.SortOrder = orderAscending
	}

	if si := v.Get("startIndex"); si != "" {
		if n, err := strconv.Atoi(si); err == nil {
			if n < 1 {
				n = 1
			}
			params.StartIndex = n
		}
	}

	if count := v.Get("count"); count != "" {
		if n, err := strconv.Atoi(count); err == nil {
			// RFC 7644 §3.4.2.4: a negative count SHALL be interpreted as 0.
			if n < 0 {
				n = 0
			}
			params.Count = n
			params.CountSet = true
		}
	}

	if attrs := v.Get("attributes"); attrs != "" {
		for _, a := range strings.Split(attrs, ",") {
			a = strings.TrimSpace(a)
			if a != "" {
				params.Attributes = append(params.Attributes, a)
			}
		}
	}

	if excl := v.Get("excludedAttributes"); excl != "" {
		for _, a := range strings.Split(excl, ",") {
			a = strings.TrimSpace(a)
			if a != "" {
				params.ExcludedAttributes = append(params.ExcludedAttributes, a)
			}
		}
	}

	return params
}

type ListResponse struct {
	Schemas      []string      `json:"schemas"`
	TotalResults int           `json:"totalResults"`
	StartIndex   int           `json:"startIndex"`
	ItemsPerPage int           `json:"itemsPerPage"`
	Resources    []interface{} `json:"Resources"`
}

func NewListResponse(totalResults, startIndex, itemsPerPage int, resources []interface{}) *ListResponse {
	if resources == nil {
		resources = []interface{}{}
	}
	return &ListResponse{
		Schemas:      []string{scimListResponseSchema},
		TotalResults: totalResults,
		StartIndex:   startIndex,
		ItemsPerPage: itemsPerPage,
		Resources:    resources,
	}
}

const scimSearchRequestSchema = "urn:ietf:params:scim:api:messages:2.0:SearchRequest"

// SearchRequest is the body of POST /.search (RFC 7644 §3.4.3).
type SearchRequest struct {
	Schemas            []string `json:"schemas"`
	Attributes         []string `json:"attributes"`
	ExcludedAttributes []string `json:"excludedAttributes"`
	Filter             string   `json:"filter"`
	SortBy             string   `json:"sortBy"`
	SortOrder          string   `json:"sortOrder"`
	StartIndex         *int     `json:"startIndex"`
	Count              *int     `json:"count"`
}

// Validate checks that, when present, schemas contains the SearchRequest URN.
func (sr *SearchRequest) Validate() *SCIMError {
	if len(sr.Schemas) == 0 {
		return nil
	}
	for _, s := range sr.Schemas {
		if s == scimSearchRequestSchema {
			return nil
		}
	}
	return NewSCIMError(http.StatusBadRequest, ErrTypeInvalidSyntax,
		"schemas must contain "+scimSearchRequestSchema)
}

// Apply overlays the values set in the search request onto params.
func (sr *SearchRequest) Apply(params *ListParams) {
	if sr.Filter != "" {
		params.Filter = sr.Filter
	}
	if sr.SortBy != "" {
		params.SortBy = sr.SortBy
	}
	switch strings.ToLower(sr.SortOrder) {
	case orderDescending:
		params.SortOrder = orderDescending
	case orderAscending:
		params.SortOrder = orderAscending
	}
	if sr.StartIndex != nil {
		params.StartIndex = max(*sr.StartIndex, 1)
	}
	if sr.Count != nil {
		params.Count = max(*sr.Count, 0)
		params.CountSet = true
	}
	if len(sr.Attributes) > 0 {
		params.Attributes = sr.Attributes
	}
	if len(sr.ExcludedAttributes) > 0 {
		params.ExcludedAttributes = sr.ExcludedAttributes
	}
}
