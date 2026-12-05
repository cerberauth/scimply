package resource

import (
	"errors"
	"strings"
	"testing"
)

type mapDefs map[string]AttrDef

func (m mapDefs) Lookup(p AttributePath) (AttrDef, bool) {
	key := p.AttributeName
	if p.SubAttribute != "" {
		key += "." + p.SubAttribute
	}
	d, ok := m[key]
	return d, ok
}

var testDefs = mapDefs{
	"id":            {Type: "string", CaseExact: true},
	"userName":      {Type: "string"},
	"active":        {Type: "boolean"},
	"photo":         {Type: "binary"},
	"lastLogin":     {Type: "dateTime"},
	"emails.value":  {Type: "string"},
	"manager.value": {Type: "string", CaseExact: true},
	"emails.type":   {Type: "string", CaseExact: true},
	"meta.created":  {Type: "dateTime"},
}

func evalWith(t *testing.T, filter string, attrs map[string]interface{}) bool {
	t.Helper()
	return EvalFilterWith(mustParseFilter(t, filter), makeUser(attrs), testDefs)
}

func TestEvalFilterWith_CaseExact(t *testing.T) {
	attrs := map[string]interface{}{"id": "AbC123", "userName": "BJensen"}

	if evalWith(t, `id eq "abc123"`, attrs) {
		t.Error("id is caseExact: eq must not match a different case")
	}
	if !evalWith(t, `id eq "AbC123"`, attrs) {
		t.Error("id eq exact value should match")
	}
	for _, f := range []string{`id co "abc"`, `id sw "abc"`, `id ew "c123"`} {
		if evalWith(t, f, attrs) {
			t.Errorf("%s must not match on a caseExact attribute", f)
		}
	}
	if !evalWith(t, `userName eq "bjensen"`, attrs) {
		t.Error("userName is not caseExact: eq should ignore case")
	}
	if !evalWith(t, `userName sw "BJ"`, attrs) {
		t.Error("userName is not caseExact: sw should ignore case")
	}
}

func TestEvalFilterWith_ValuePathUsesParentDefs(t *testing.T) {
	attrs := map[string]interface{}{"emails": []interface{}{
		map[string]interface{}{"type": "Work", "value": "A@x.io"},
	}}
	if evalWith(t, `emails[type eq "work"]`, attrs) {
		t.Error("emails.type is caseExact: must not match")
	}
	if !evalWith(t, `emails[type eq "Work" and value eq "a@x.io"]`, attrs) {
		t.Error("emails.value is not caseExact: should match")
	}
}

func TestEvalFilterWith_OrderingIsCaseConsistent(t *testing.T) {
	attrs := map[string]interface{}{"userName": "Bob"}
	if !evalWith(t, `userName gt "alice"`, attrs) || evalWith(t, `userName lt "alice"`, attrs) {
		t.Error("ordering on non-caseExact strings should be case-insensitive")
	}
}

func TestEvalFilterWith_DateTimeChronological(t *testing.T) {
	attrs := map[string]interface{}{"lastLogin": "2024-01-01T12:00:00+02:00"}
	if !evalWith(t, `lastLogin eq "2024-01-01T10:00:00Z"`, attrs) {
		t.Error("same instant in different offsets should be equal")
	}
	if !evalWith(t, `lastLogin eq "2024-01-01T10:00:00.000Z"`, attrs) {
		t.Error("fractional seconds should not matter")
	}
	if !evalWith(t, `lastLogin gt "2024-01-01T09:59:59Z"`, attrs) {
		t.Error("gt should compare chronologically")
	}
	if !evalWith(t, `lastLogin lt "2024-01-01T09:00:00-05:00"`, attrs) {
		t.Error("lt should compare chronologically across offsets (10:00Z < 14:00Z)")
	}
}

func TestEvalFilter_NoDefsUnchanged(t *testing.T) {
	r := makeUser(map[string]interface{}{"id": "AbC"})
	if !EvalFilter(mustParseFilter(t, `id eq "abc"`), r) {
		t.Error("without definitions comparison stays case-insensitive")
	}
}

func TestValidateFilter(t *testing.T) {
	for _, f := range []string{`active gt true`, `photo ge "abc"`, `active lt false`} {
		err := ValidateFilter(mustParseFilter(t, f), testDefs)
		if !errors.Is(err, ErrBadFilter) {
			t.Errorf("ValidateFilter(%q) = %v, want ErrBadFilter", f, err)
		}
	}
	for _, f := range []string{`active eq true`, `userName gt "a"`, `lastLogin ge "2024-01-01T00:00:00Z"`, `emails[value gt "a"]`} {
		if err := ValidateFilter(mustParseFilter(t, f), testDefs); err != nil {
			t.Errorf("ValidateFilter(%q) = %v, want nil", f, err)
		}
	}
	if err := ValidateFilter(mustParseFilter(t, `active gt true`), nil); err != nil {
		t.Errorf("nil defs must not validate, got %v", err)
	}
}

func TestSortResourcesWith_DateTimeAndCaseExact(t *testing.T) {
	mk := func(v string) *Resource { return makeUser(map[string]interface{}{"lastLogin": v, "id": v}) }
	rs := []*Resource{mk("2024-01-01T12:00:00+05:00"), mk("2024-01-01T08:00:00Z"), mk("2023-12-31T23:00:00-02:00")}
	SortResourcesWith(rs, "lastLogin", SortAscending, testDefs)
	got := []string{rs[0].Attributes["lastLogin"].(string), rs[1].Attributes["lastLogin"].(string), rs[2].Attributes["lastLogin"].(string)}
	want := []string{"2023-12-31T23:00:00-02:00", "2024-01-01T12:00:00+05:00", "2024-01-01T08:00:00Z"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("sort order = %v, want %v", got, want)
	}

	ids := []*Resource{mk("b"), mk("B"), mk("a")}
	SortResourcesWith(ids, "id", SortAscending, testDefs)
	if ids[0].ID != "" || ids[0].Attributes["id"] != "B" {
		t.Errorf("caseExact sort should place uppercase first, got %v", ids[0].Attributes["id"])
	}
}
