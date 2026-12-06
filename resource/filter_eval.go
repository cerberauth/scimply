package resource

import (
	"fmt"
	"math"
	"strings"
)

// EvalFilter is the entry point for evaluating a parsed SCIM filter expression
// against a resource. It converts the resource to a plain map so that the
// recursive evalExpr can work with a uniform data structure regardless of how
// attributes are internally stored.
func EvalFilter(expr FilterExpression, res *Resource) bool {
	return EvalFilterWith(expr, res, nil)
}

// EvalFilterWith is EvalFilter made schema-aware: defs supplies each
// attribute's type and caseExact characteristic, which select the comparator
// (RFC 7644 §3.4.2.2). A nil defs behaves like EvalFilter.
func EvalFilterWith(expr FilterExpression, res *Resource, defs AttrDefs) bool {
	if res == nil {
		return false
	}
	return evalExprCtx(&evalCtx{defs: defs}, expr, res.ToMap())
}

// evalCtx carries schema information through the recursive evaluation. parent
// is the multi-valued attribute of the enclosing value-path filter, against
// which relative attribute names are resolved.
type evalCtx struct {
	defs   AttrDefs
	parent *AttributePath
}

// evalExpr dispatches to the appropriate evaluator based on the expression node type.
// LogicalExpression uses short-circuit evaluation: AND returns false immediately when
// the left side is false; OR returns true immediately when the left side is true.
// This mirrors standard boolean semantics and avoids unnecessary recursive calls.
func evalExpr(expr FilterExpression, attrs map[string]interface{}) bool {
	return evalExprCtx(&evalCtx{}, expr, attrs)
}

func evalExprCtx(c *evalCtx, expr FilterExpression, attrs map[string]interface{}) bool {
	switch e := expr.(type) {
	case *AttrExpression:
		return evalAttrExpr(c, e, attrs)
	case *LogicalExpression:
		left := evalExprCtx(c, e.Left, attrs)
		switch e.Op {
		case LogicalAnd:
			if !left {
				return false
			}
			return evalExprCtx(c, e.Right, attrs)
		case LogicalOr:
			if left {
				return true
			}
			return evalExprCtx(c, e.Right, attrs)
		}
	case *NotExpression:
		return !evalExprCtx(c, e.Inner, attrs)
	case *ValuePathExpression:
		return evalValuePath(c, e, attrs)
	}
	return false
}

// evalAttrExpr evaluates a single attribute comparison against the attrs map.
// For multi-valued attributes (arrays), it performs an ANY match: if at least
// one element satisfies the comparison the expression is true. When a sub-attribute
// is specified (e.g. emails.value), each array element is expected to be a map
// and only the sub-attribute field is extracted for comparison.
func evalAttrExpr(c *evalCtx, e *AttrExpression, attrs map[string]interface{}) bool {
	val := getAttrValue(attrs, e.Path)
	def := lookupDef(c.defs, e.Path, c.parent)

	if e.Operator == OpPr {
		return val != nil
	}

	if arr, ok := toSlice(val); ok {
		for _, elem := range arr {
			var cmpVal interface{}
			if e.Path.SubAttribute != "" {
				if m, ok := elem.(map[string]interface{}); ok {
					cmpVal = lookupKey(m, e.Path.SubAttribute)
				}
			} else {
				cmpVal = elem
			}
			if compareValuesDef(e.Operator, cmpVal, e.Value, def) {
				return true
			}
		}
		return false
	}

	return compareValuesDef(e.Operator, val, e.Value, def)
}

// evalValuePath handles the SCIM value-path filter syntax: attr[subFilter].
// It retrieves the named attribute, then evaluates subFilter against each
// element of the array. If the attribute is a single complex object (not an
// array) the filter is evaluated directly against that object's fields.
func evalValuePath(c *evalCtx, e *ValuePathExpression, attrs map[string]interface{}) bool {
	inner := &evalCtx{defs: c.defs, parent: &e.Path}
	val := lookupKey(schemaScope(attrs, e.Path.Schema), e.Path.AttributeName)
	if val == nil {
		return false
	}
	arr, ok := toSlice(val)
	if !ok {
		// Attribute is a single complex object, not an array.
		if m, ok := val.(map[string]interface{}); ok {
			return evalExprCtx(inner, e.Filter, m)
		}
		return false
	}
	for _, elem := range arr {
		if m, ok := elem.(map[string]interface{}); ok {
			if evalExprCtx(inner, e.Filter, m) {
				return true
			}
		}
	}
	return false
}

func getAttrValue(attrs map[string]interface{}, path AttributePath) interface{} {
	val := lookupKey(schemaScope(attrs, path.Schema), path.AttributeName)
	if val == nil {
		return nil
	}
	if path.SubAttribute == "" {
		return val
	}
	if m, ok := val.(map[string]interface{}); ok {
		return lookupKey(m, path.SubAttribute)
	}
	return val
}

// schemaScope returns the attribute map an attribute qualified with schemaURI
// lives in: the extension object keyed by the URN when present (e.g.
// "urn:...:enterprise:2.0:User:department"), otherwise the top-level
// attributes (core schema attributes are not nested).
func schemaScope(attrs map[string]interface{}, schemaURI string) map[string]interface{} {
	if schemaURI == "" {
		return attrs
	}
	if ext, ok := lookupKey(attrs, schemaURI).(map[string]interface{}); ok {
		return ext
	}
	return attrs
}

func lookupKey(m map[string]interface{}, key string) interface{} {
	if v, ok := m[key]; ok {
		return v
	}
	lower := strings.ToLower(key)
	for k, v := range m {
		if strings.ToLower(k) == lower {
			return v
		}
	}
	return nil
}

func toSlice(v interface{}) ([]interface{}, bool) {
	if v == nil {
		return nil, false
	}
	switch sv := v.(type) {
	case []interface{}:
		return sv, true
	case []map[string]interface{}:
		out := make([]interface{}, len(sv))
		for i, m := range sv {
			out[i] = m
		}
		return out, true
	case []string:
		out := make([]interface{}, len(sv))
		for i, s := range sv {
			out[i] = s
		}
		return out, true
	}
	return nil, false
}

// compareValuesDef compares an attribute value with a filter value. def, when
// non-nil, makes the comparison schema-aware: string operators honour caseExact
// and dateTime values are compared chronologically.
func compareValuesDef(op CompareOp, attrVal, filterVal interface{}, def *AttrDef) bool {
	switch op {
	case OpEq:
		return valuesEqualDef(attrVal, filterVal, def)
	case OpNe:
		return !valuesEqualDef(attrVal, filterVal, def)
	case OpCo:
		a, fa := toStringPair(attrVal, filterVal)
		return strings.Contains(foldIfInsensitive(a, def), foldIfInsensitive(fa, def))
	case OpSw:
		a, fa := toStringPair(attrVal, filterVal)
		return strings.HasPrefix(foldIfInsensitive(a, def), foldIfInsensitive(fa, def))
	case OpEw:
		a, fa := toStringPair(attrVal, filterVal)
		return strings.HasSuffix(foldIfInsensitive(a, def), foldIfInsensitive(fa, def))
	case OpGt:
		return orderable(def) && compareOrderDef(attrVal, filterVal, def) > 0
	case OpGe:
		return orderable(def) && compareOrderDef(attrVal, filterVal, def) >= 0
	case OpLt:
		return orderable(def) && compareOrderDef(attrVal, filterVal, def) < 0
	case OpLe:
		return orderable(def) && compareOrderDef(attrVal, filterVal, def) <= 0
	case OpPr:
		return attrVal != nil
	}
	return false
}

// orderable reports whether ordering comparisons apply: boolean and binary
// attributes have no ordering (RFC 7644 §3.4.2.2).
func orderable(def *AttrDef) bool {
	return def == nil || (def.Type != "boolean" && def.Type != "binary")
}

// valuesEqualDef compares two SCIM attribute values for equality. The
// comparison strategy depends on the runtime types and the attribute definition:
//   - Booleans are compared directly to avoid coercion to strings.
//   - Numbers (any numeric type) are compared as float64 with an epsilon of 1e-15
//     to handle floating-point imprecision (e.g., 1.0 == 1).
//   - dateTime attributes are compared as instants, so differing offsets and
//     fractional seconds do not matter.
//   - Everything else is compared as text: case-insensitively unless the
//     attribute is caseExact.
func valuesEqualDef(a, b interface{}, def *AttrDef) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	ab, aIsBool := a.(bool)
	bb, bIsBool := b.(bool)
	if aIsBool && bIsBool {
		return ab == bb
	}
	af, aIsFloat := toFloat(a)
	bf, bIsFloat := toFloat(b)
	if aIsFloat && bIsFloat {
		return math.Abs(af-bf) < 1e-15
	}
	if isDateTime(def) {
		at, aOK := parseDateTime(a)
		bt, bOK := parseDateTime(b)
		if aOK && bOK {
			return at.Equal(bt)
		}
	}
	as, bs := fmt.Sprintf("%v", a), fmt.Sprintf("%v", b)
	if isCaseExact(def) {
		return as == bs
	}
	return strings.EqualFold(as, bs)
}

func toStringPair(a, b interface{}) (string, string) {
	return fmt.Sprintf("%v", a), fmt.Sprintf("%v", b)
}

func toFloat(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	}
	return 0, false
}

func compareOrderDef(a, b interface{}, def *AttrDef) int {
	af, aIsFloat := toFloat(a)
	bf, bIsFloat := toFloat(b)
	if aIsFloat && bIsFloat {
		if af < bf {
			return -1
		}
		if af > bf {
			return 1
		}
		return 0
	}
	if isDateTime(def) {
		at, aOK := parseDateTime(a)
		bt, bOK := parseDateTime(b)
		if aOK && bOK {
			return at.Compare(bt)
		}
	}
	as := fmt.Sprintf("%v", a)
	bs := fmt.Sprintf("%v", b)
	if isCaseExact(def) {
		return strings.Compare(as, bs)
	}
	// Consistent with eq/co/sw/ew: non-caseExact strings order case-insensitively.
	return strings.Compare(strings.ToLower(as), strings.ToLower(bs))
}
