package server

import (
	"net/http"
	"strings"

	"github.com/cerberauth/scimply/protocol"
	"github.com/cerberauth/scimply/resource"
	"github.com/cerberauth/scimply/schema"
)

// pathNode is a node of the tree built from "attributes" / "excludedAttributes"
// paths. all means the whole attribute (or schema) is selected; otherwise kids
// holds the selected sub-attributes, keyed by lower-cased name.
type pathNode struct {
	all  bool
	kids map[string]*pathNode
}

func (n *pathNode) child(name string) *pathNode {
	if n == nil {
		return nil
	}
	return n.kids[name]
}

func (n *pathNode) add(parts []string) {
	if len(parts) == 0 {
		n.all = true
		return
	}
	if n.kids == nil {
		n.kids = make(map[string]*pathNode)
	}
	kid, ok := n.kids[parts[0]]
	if !ok {
		kid = &pathNode{}
		n.kids[parts[0]] = kid
	}
	kid.add(parts[1:])
}

// buildPathTree parses attribute paths into a tree rooted at schema URNs. A
// path without a URN prefix belongs to the core schema; a path equal to a
// schema URN selects the whole schema (RFC 7644 §3.10).
func buildPathTree(paths []string, coreID string, extIDs []string) *pathNode {
	root := &pathNode{}
	known := append([]string{coreID}, extIDs...)
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		lp := strings.ToLower(p)
		schemaID, rest := strings.ToLower(coreID), lp
		if strings.HasPrefix(lp, "urn:") {
			matched := false
			for _, id := range known {
				lid := strings.ToLower(id)
				if lp == lid {
					schemaID, rest, matched = lid, "", true
					break
				}
				if strings.HasPrefix(lp, lid+":") {
					schemaID, rest, matched = lid, lp[len(lid)+1:], true
					break
				}
			}
			if !matched {
				continue
			}
		}
		var parts []string
		if rest != "" {
			parts = strings.Split(rest, ".")
		}
		root.add(append([]string{schemaID}, parts...))
	}
	return root
}

func findAttrDef(defs []schema.Attribute, name string) *schema.Attribute {
	for i := range defs {
		if strings.EqualFold(defs[i].Name, name) {
			return &defs[i]
		}
	}
	return nil
}

// projectAttrs applies the "returned" characteristic and the attributes /
// excludedAttributes selection to m in place (RFC 7644 §3.9, RFC 7643 §7):
//   - returned "always" attributes are never removed;
//   - returned "request" attributes appear only when listed in attributes;
//   - returned "default" attributes appear unless attributes is given and does
//     not list them, or excludedAttributes lists them.
//
// sel and excl are the nodes whose kids are the attribute names to select or
// exclude; hasAttrs reports whether an attributes selection is in effect.
func projectAttrs(m map[string]interface{}, defs []schema.Attribute, sel, excl *pathNode, hasAttrs bool) {
	for k, v := range m {
		def := findAttrDef(defs, k)
		if def == nil || def.Returned == schema.ReturnedAlways {
			continue
		}
		name := strings.ToLower(k)

		if hasAttrs {
			n := sel.child(name)
			switch {
			case n == nil:
				delete(m, k)
			case !n.all && len(n.kids) > 0:
				keepSubAttributes(v, n)
			}
			continue
		}
		if def.Returned == schema.ReturnedRequest {
			delete(m, k)
			continue
		}
		if e := excl.child(name); e != nil {
			if e.all {
				delete(m, k)
			} else {
				dropSubAttributes(v, e)
			}
		}
	}
}

func eachComplex(v interface{}, fn func(map[string]interface{})) {
	switch val := v.(type) {
	case map[string]interface{}:
		fn(val)
	case []interface{}:
		for _, item := range val {
			if im, ok := item.(map[string]interface{}); ok {
				fn(im)
			}
		}
	}
}

func keepSubAttributes(v interface{}, n *pathNode) {
	eachComplex(v, func(m map[string]interface{}) {
		for k := range m {
			if n.child(strings.ToLower(k)) == nil {
				delete(m, k)
			}
		}
	})
}

func dropSubAttributes(v interface{}, n *pathNode) {
	eachComplex(v, func(m map[string]interface{}) {
		for k := range m {
			if e := n.child(strings.ToLower(k)); e != nil && e.all {
				delete(m, k)
			}
		}
	})
}

// projectResource serializes res and applies the attributes / excludedAttributes
// parameters. Passing no parameters still drops "returned: request" attributes.
func (s *Server) projectResource(resourceType string, res *resource.Resource, attrs, excluded []string) map[string]interface{} {
	m := s.resourceToMap(resourceType, res)

	rt, ok := s.cfg.registry.ResourceTypeByName(resourceType)
	if !ok {
		return m
	}
	core, ok := s.cfg.registry.SchemaByID(rt.Schema)
	if !ok {
		return m
	}

	extIDs := make([]string, 0, len(rt.SchemaExtensions))
	for _, ext := range rt.SchemaExtensions {
		extIDs = append(extIDs, ext.Schema)
	}
	// RFC 7644 §3.9: excludedAttributes is ignored when attributes is given.
	hasAttrs := len(attrs) > 0
	var selRoot, exclRoot *pathNode
	if hasAttrs {
		selRoot = buildPathTree(attrs, rt.Schema, extIDs)
	} else {
		exclRoot = buildPathTree(excluded, rt.Schema, extIDs)
	}
	root := selRoot
	if !hasAttrs {
		root = exclRoot
	}
	coreNode := root.child(strings.ToLower(rt.Schema))

	var coreSel, coreExcl *pathNode
	if hasAttrs {
		coreSel = coreNode
	} else {
		coreExcl = coreNode
	}
	projectAttrs(m, core.Attributes, coreSel, coreExcl, hasAttrs)

	for _, ext := range rt.SchemaExtensions {
		extSchema, ok := s.cfg.registry.SchemaByID(ext.Schema)
		if !ok {
			continue
		}
		extNode := root.child(strings.ToLower(ext.Schema))
		for k, v := range m {
			if !strings.EqualFold(k, ext.Schema) {
				continue
			}
			extMap, ok := v.(map[string]interface{})
			if !ok {
				continue
			}
			switch {
			case hasAttrs && extNode == nil:
				delete(m, k)
				continue
			case hasAttrs && extNode.all:
				projectAttrs(extMap, extSchema.Attributes, nil, nil, false)
			case hasAttrs:
				projectAttrs(extMap, extSchema.Attributes, extNode, nil, true)
			case extNode != nil && extNode.all:
				delete(m, k)
				continue
			default:
				projectAttrs(extMap, extSchema.Attributes, nil, extNode, false)
			}
			if len(extMap) == 0 {
				delete(m, k)
			}
		}
	}
	return m
}

// queryProjection returns the attributes and excludedAttributes query
// parameters of a request.
func queryProjection(r *http.Request) (attrs, excluded []string) {
	params := protocol.ParseListParams(r)
	return params.Attributes, params.ExcludedAttributes
}
