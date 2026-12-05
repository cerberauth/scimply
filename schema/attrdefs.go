package schema

import (
	"strings"

	"github.com/cerberauth/scimply/resource"
)

// attrDefs resolves attribute definitions for one resource type from its core
// schema and schema extensions. It implements resource.AttrDefs.
type attrDefs struct {
	schemas []*Schema
}

// AttrDefs returns the attribute definitions of the named resource type,
// used to make filtering and sorting honour caseExact and attribute types.
// It returns nil when the resource type is not registered.
func (r *Registry) AttrDefs(resourceType string) resource.AttrDefs {
	rt, ok := r.ResourceTypeByName(resourceType)
	if !ok {
		return nil
	}
	d := &attrDefs{}
	if core, ok := r.SchemaByID(rt.Schema); ok {
		d.schemas = append(d.schemas, core)
	}
	for _, ext := range rt.SchemaExtensions {
		if sch, ok := r.SchemaByID(ext.Schema); ok {
			d.schemas = append(d.schemas, sch)
		}
	}
	return d
}

// Lookup implements resource.AttrDefs.
func (d *attrDefs) Lookup(path resource.AttributePath) (resource.AttrDef, bool) {
	if strings.EqualFold(path.AttributeName, "meta") && path.Schema == "" {
		return metaDef(path.SubAttribute)
	}
	for _, sch := range d.schemas {
		if path.Schema != "" && !strings.EqualFold(sch.ID, path.Schema) {
			continue
		}
		attr := sch.AttributeByName(path.AttributeName)
		if attr == nil {
			continue
		}
		if path.SubAttribute != "" {
			var sub *Attribute
			for i := range attr.SubAttributes {
				if strings.EqualFold(attr.SubAttributes[i].Name, path.SubAttribute) {
					sub = &attr.SubAttributes[i]
					break
				}
			}
			if sub == nil {
				return resource.AttrDef{}, false
			}
			attr = sub
		}
		return toAttrDef(attr), true
	}
	return resource.AttrDef{}, false
}

func toAttrDef(a *Attribute) resource.AttrDef {
	// References are caseExact (RFC 7643 erratum 6001).
	return resource.AttrDef{Type: string(a.Type), CaseExact: a.CaseExact || a.Type == TypeReference}
}

func metaDef(sub string) (resource.AttrDef, bool) {
	switch strings.ToLower(sub) {
	case "created", "lastmodified":
		return resource.AttrDef{Type: string(TypeDateTime)}, true
	case "resourcetype":
		return resource.AttrDef{Type: string(TypeString), CaseExact: true}, true
	case "location", "version":
		return resource.AttrDef{Type: string(TypeString), CaseExact: true}, true
	}
	return resource.AttrDef{}, false
}
