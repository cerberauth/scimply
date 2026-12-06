package resource

import (
	"fmt"
	"strings"
	"time"
)

// AttrDef is the subset of a schema attribute definition that influences how
// filters and sorting compare values.
type AttrDef struct {
	// Type is the SCIM attribute type: "string", "boolean", "decimal",
	// "integer", "dateTime", "binary", "reference" or "complex".
	Type      string
	CaseExact bool
}

// AttrDefs resolves attribute definitions for a resource type. A nil AttrDefs
// means no schema information is available: strings compare case-insensitively
// and every value is compared by its textual form.
type AttrDefs interface {
	// Lookup returns the definition of the attribute (or sub-attribute) at path.
	Lookup(path AttributePath) (AttrDef, bool)
}

func lookupDef(defs AttrDefs, path AttributePath, parent *AttributePath) *AttrDef {
	if defs == nil {
		return nil
	}
	if parent != nil {
		path = AttributePath{Schema: parent.Schema, AttributeName: parent.AttributeName, SubAttribute: path.AttributeName}
	}
	def, ok := defs.Lookup(path)
	if !ok {
		return nil
	}
	return &def
}

// ValidateFilter reports an error wrapping ErrBadFilter when the filter uses an
// operator the target attribute's type does not support: ordering comparisons
// (gt, ge, lt, le) on boolean and binary attributes (RFC 7644 §3.4.2.2).
func ValidateFilter(expr FilterExpression, defs AttrDefs) error {
	if defs == nil {
		return nil
	}
	return validateFilter(expr, defs, nil)
}

func validateFilter(expr FilterExpression, defs AttrDefs, parent *AttributePath) error {
	switch e := expr.(type) {
	case *AttrExpression:
		switch e.Operator {
		case OpGt, OpGe, OpLt, OpLe:
			if def := lookupDef(defs, e.Path, parent); def != nil && (def.Type == "boolean" || def.Type == "binary") {
				return fmt.Errorf("%w: operator %s is not supported on %s attribute %q", ErrBadFilter, e.Operator, def.Type, e.Path.String())
			}
		}
	case *LogicalExpression:
		if err := validateFilter(e.Left, defs, parent); err != nil {
			return err
		}
		return validateFilter(e.Right, defs, parent)
	case *NotExpression:
		return validateFilter(e.Inner, defs, parent)
	case *ValuePathExpression:
		p := e.Path
		return validateFilter(e.Filter, defs, &p)
	}
	return nil
}

func parseDateTime(v interface{}) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, true
	case string:
		parsed, err := time.Parse(time.RFC3339Nano, t)
		return parsed, err == nil
	}
	return time.Time{}, false
}

func isCaseExact(def *AttrDef) bool {
	return def != nil && def.CaseExact
}

func isDateTime(def *AttrDef) bool {
	return def != nil && def.Type == "dateTime"
}

func foldIfInsensitive(s string, def *AttrDef) string {
	if isCaseExact(def) {
		return s
	}
	return strings.ToLower(s)
}
