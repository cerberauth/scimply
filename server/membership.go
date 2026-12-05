package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/cerberauth/scimply/protocol"
	"github.com/cerberauth/scimply/resource"
	"github.com/cerberauth/scimply/store"
)

const (
	userResourceType  = "User"
	groupResourceType = "Group"

	membersAttr     = "members"
	groupsAttr      = "groups"
	memberValueAttr = "value"

	// membershipChunk bounds how many ids go into one membership filter, and
	// membershipPage is the page size used when scanning matching groups.
	membershipChunk = 50
	membershipPage  = 100
)

func (s *Server) hasGroupType() bool {
	_, ok := s.cfg.registry.ResourceTypeByName(groupResourceType)
	return ok
}

func membersEqFilter(ids []string) resource.FilterExpression {
	var expr resource.FilterExpression
	for _, id := range ids {
		eq := &resource.AttrExpression{
			Path:     resource.AttributePath{AttributeName: membersAttr, SubAttribute: memberValueAttr},
			Operator: resource.OpEq,
			Value:    id,
		}
		if expr == nil {
			expr = eq
		} else {
			expr = &resource.LogicalExpression{Left: expr, Op: resource.LogicalOr, Right: eq}
		}
	}
	return expr
}

// groupsWithMembers returns every Group listing at least one of ids as a
// member, paging through the store.
func (s *Server) groupsWithMembers(ctx context.Context, ids []string) ([]*resource.Resource, error) {
	var groups []*resource.Resource
	for start := 1; ; {
		res, err := s.cfg.store.List(ctx, groupResourceType, store.ListParams{
			Filter:     membersEqFilter(ids),
			StartIndex: start,
			Count:      membershipPage,
		})
		if err != nil {
			return nil, err
		}
		groups = append(groups, res.Resources...)
		if len(res.Resources) == 0 || start-1+len(res.Resources) >= res.TotalResults {
			return groups, nil
		}
		start += len(res.Resources)
	}
}

func memberValues(g *resource.Resource) []map[string]interface{} {
	raw, _ := g.Attributes[membersAttr].([]interface{})
	out := make([]map[string]interface{}, 0, len(raw))
	for _, m := range raw {
		if mm, ok := m.(map[string]interface{}); ok {
			out = append(out, mm)
		}
	}
	return out
}

func stringAttr(m map[string]interface{}, key string) string {
	v, _ := m[key].(string)
	return v
}

// populateGroups derives the readOnly User "groups" attribute from Group
// membership (RFC 7643 §4.1.2) on the given resources.
func (s *Server) populateGroups(ctx context.Context, r *http.Request, resourceType string, resources ...*resource.Resource) error {
	if !strings.EqualFold(resourceType, userResourceType) || !s.hasGroupType() {
		return nil
	}
	for start := 0; start < len(resources); start += membershipChunk {
		end := min(start+membershipChunk, len(resources))
		chunk := resources[start:end]

		ids := make([]string, 0, len(chunk))
		for _, res := range chunk {
			delete(res.Attributes, groupsAttr)
			ids = append(ids, res.ID)
		}
		groups, err := s.groupsWithMembers(ctx, ids)
		if err != nil {
			return err
		}
		byUser := make(map[string][]interface{})
		for _, g := range groups {
			ref := map[string]interface{}{
				"$ref": s.resourceLocation(r, groupResourceType, g.ID),
				"type": "direct",
			}
			if dn := stringAttr(g.Attributes, "displayName"); dn != "" {
				ref["display"] = dn
			}
			seen := map[string]bool{}
			for _, m := range memberValues(g) {
				uid := stringAttr(m, memberValueAttr)
				if uid == "" || seen[uid] {
					continue
				}
				seen[uid] = true
				entry := map[string]interface{}{"value": g.ID}
				for k, v := range ref {
					entry[k] = v
				}
				byUser[uid] = append(byUser[uid], entry)
			}
		}
		for _, res := range chunk {
			if gs := byUser[res.ID]; len(gs) > 0 {
				res.Attributes[groupsAttr] = gs
			}
		}
	}
	return nil
}

// enrichMembers fills the "type", "$ref" and "display" sub-attributes of Group
// members that the client did not provide, by looking the member up as a User
// and then as a Group.
func (s *Server) enrichMembers(ctx context.Context, r *http.Request, resourceType string, resources ...*resource.Resource) {
	if !strings.EqualFold(resourceType, groupResourceType) {
		return
	}
	type info struct {
		typ, display string
		found        bool
	}
	cache := map[string]info{}
	lookup := func(id string) info {
		if in, ok := cache[id]; ok {
			return in
		}
		var in info
		for _, typ := range []string{userResourceType, groupResourceType} {
			if _, ok := s.cfg.registry.ResourceTypeByName(typ); !ok {
				continue
			}
			res, err := s.cfg.store.Get(ctx, typ, id)
			if err != nil {
				continue
			}
			in = info{typ: typ, found: true}
			switch typ {
			case userResourceType:
				in.display = stringAttr(res.Attributes, "displayName")
				if in.display == "" {
					in.display = stringAttr(res.Attributes, "userName")
				}
			default:
				in.display = stringAttr(res.Attributes, "displayName")
			}
			break
		}
		cache[id] = in
		return in
	}

	for _, g := range resources {
		for _, m := range memberValues(g) {
			id := stringAttr(m, memberValueAttr)
			if id == "" {
				continue
			}
			if m["type"] != nil && m["$ref"] != nil && m["display"] != nil {
				continue
			}
			in := lookup(id)
			if !in.found {
				continue
			}
			if m["type"] == nil {
				m["type"] = in.typ
			}
			if m["$ref"] == nil {
				m["$ref"] = s.resourceLocation(r, in.typ, id)
			}
			if m["display"] == nil && in.display != "" {
				m["display"] = in.display
			}
		}
	}
}

// prepareForResponse applies the membership-derived attributes to resources
// about to be serialized.
func (s *Server) prepareForResponse(ctx context.Context, r *http.Request, resourceType string, resources ...*resource.Resource) *protocol.SCIMError {
	if err := s.populateGroups(ctx, r, resourceType, resources...); err != nil {
		return protocol.ErrorFromStoreError(err)
	}
	s.enrichMembers(ctx, r, resourceType, resources...)
	return nil
}

// removeFromGroups drops a deleted resource from every Group's members so no
// dangling membership remains.
func (s *Server) removeFromGroups(ctx context.Context, id string) {
	if !s.hasGroupType() {
		return
	}
	groups, err := s.groupsWithMembers(ctx, []string{id})
	if err != nil {
		s.cfg.logger.Error("scim: listing groups of deleted resource", "id", id, "error", err)
		return
	}
	op := resource.PatchOp{
		Op: resource.PatchOpRemove,
		Path: &resource.PatchPath{
			Attribute: resource.AttributePath{AttributeName: membersAttr},
			ValueFilter: &resource.AttrExpression{
				Path:     resource.AttributePath{AttributeName: memberValueAttr},
				Operator: resource.OpEq,
				Value:    id,
			},
		},
	}
	for _, g := range groups {
		if g.ID == id {
			continue
		}
		if _, err := s.cfg.store.Patch(ctx, groupResourceType, g.ID, []resource.PatchOp{op}); err != nil {
			s.cfg.logger.Error("scim: removing deleted resource from group", "group", g.ID, "id", id, "error", err)
		}
	}
}

// stripReadOnlyGroups discards a client-supplied "groups" attribute, which is
// readOnly on User (RFC 7644 §3.3, §3.5.1: readOnly values are ignored).
func stripReadOnlyGroups(resourceType string, attrs map[string]interface{}) {
	if !strings.EqualFold(resourceType, userResourceType) {
		return
	}
	for k := range attrs {
		if strings.EqualFold(k, groupsAttr) {
			delete(attrs, k)
		}
	}
}

// rejectGroupsPatch returns a 400 mutability error when a PATCH tries to modify
// the readOnly User "groups" attribute (RFC 7644 §3.5.2).
func rejectGroupsPatch(resourceType string, ops []resource.PatchOp) *protocol.SCIMError {
	if !strings.EqualFold(resourceType, userResourceType) {
		return nil
	}
	for _, op := range ops {
		targets := false
		if op.Path == nil {
			if vm, ok := op.Value.(map[string]interface{}); ok {
				for k := range vm {
					if strings.EqualFold(k, groupsAttr) {
						targets = true
					}
				}
			}
		} else if strings.EqualFold(op.Path.Attribute.AttributeName, groupsAttr) {
			targets = true
		}
		if targets {
			return protocol.NewSCIMError(http.StatusBadRequest, protocol.ErrTypeMutability,
				fmt.Sprintf("attribute %q is readOnly", groupsAttr))
		}
	}
	return nil
}
