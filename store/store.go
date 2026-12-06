package store

import (
	"context"

	"github.com/cerberauth/scimply/resource"
)

type SortOrder int

const (
	SortAscending SortOrder = iota
	SortDescending
)

type ListParams struct {
	Filter             resource.FilterExpression
	SortBy             string
	SortOrder          SortOrder
	StartIndex         int
	Count              int
	Attributes         []string
	ExcludedAttributes []string
	// Attrs optionally supplies attribute definitions so filtering and sorting
	// honour caseExact and attribute types. Nil keeps case-insensitive text
	// comparison for every attribute.
	Attrs resource.AttrDefs
}

type ListResult struct {
	Resources    []*resource.Resource
	TotalResults int
	StartIndex   int
	ItemsPerPage int
	// Deprecated: the server ignores this field. A store that cannot apply the
	// filter natively must filter, sort and paginate itself, typically with
	// ClientFilter.
	NeedsClientFilter bool
}

type ResourceStore interface {
	Create(ctx context.Context, resourceType string, res *resource.Resource) (*resource.Resource, error)

	Get(ctx context.Context, resourceType string, id string) (*resource.Resource, error)

	List(ctx context.Context, resourceType string, params ListParams) (*ListResult, error)

	Replace(ctx context.Context, resourceType string, id string, res *resource.Resource) (*resource.Resource, error)

	Patch(ctx context.Context, resourceType string, id string, ops []resource.PatchOp) (*resource.Resource, error)

	Delete(ctx context.Context, resourceType string, id string) error
}
