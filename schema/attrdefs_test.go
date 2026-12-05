package schema

import (
	"testing"

	"github.com/cerberauth/scimply/resource"
)

func TestRegistry_AttrDefs(t *testing.T) {
	reg := NewRegistry()
	reg.RegisterDefaults()
	defs := reg.AttrDefs("User")
	if defs == nil {
		t.Fatal("AttrDefs(User) = nil")
	}

	cases := []struct {
		path      resource.AttributePath
		typ       string
		caseExact bool
	}{
		{resource.AttributePath{AttributeName: "id"}, "string", true},
		{resource.AttributePath{AttributeName: "externalId"}, "string", true},
		{resource.AttributePath{AttributeName: "userName"}, "string", false},
		{resource.AttributePath{AttributeName: "active"}, "boolean", false},
		{resource.AttributePath{AttributeName: "emails", SubAttribute: "value"}, "string", false},
		{resource.AttributePath{AttributeName: "groups", SubAttribute: "$ref"}, "reference", true},
		{resource.AttributePath{AttributeName: "meta", SubAttribute: "created"}, "dateTime", false},
	}
	for _, c := range cases {
		def, ok := defs.Lookup(c.path)
		if !ok || def.Type != c.typ || def.CaseExact != c.caseExact {
			t.Errorf("Lookup(%s) = %+v, %v; want type %s caseExact %v", c.path.String(), def, ok, c.typ, c.caseExact)
		}
	}
	if _, ok := defs.Lookup(resource.AttributePath{AttributeName: "nope"}); ok {
		t.Error("unknown attribute should not resolve")
	}
	if reg.AttrDefs("Unknown") != nil {
		t.Error("AttrDefs for unknown resource type should be nil")
	}
}
