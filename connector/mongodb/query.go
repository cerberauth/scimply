package mongodb

import (
	"fmt"
	"regexp"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/cerberauth/scimply/resource"
)

func TranslateFilter(expr resource.FilterExpression) (bson.D, error) {
	return TranslateFilterWith(expr, nil)
}

// TranslateFilterWith is TranslateFilter made schema-aware: string equality and
// substring operators on attributes that are not caseExact match
// case-insensitively. A nil defs keeps MongoDB's native (case-sensitive)
// comparison. Ordering comparisons of strings are not affected.
func TranslateFilterWith(expr resource.FilterExpression, defs resource.AttrDefs) (bson.D, error) {
	if expr == nil {
		return bson.D{}, nil
	}
	return (&translator{defs: defs}).translateExpr(expr)
}

// translator carries the schema context through the recursive translation.
// parent is the multi-valued attribute of the enclosing value-path filter.
type translator struct {
	defs   resource.AttrDefs
	parent *resource.AttributePath
}

// caseInsensitive reports whether comparisons on e's attribute must ignore
// case: the value is a string and the attribute is a non-caseExact string.
func (t *translator) caseInsensitive(e *resource.AttrExpression) bool {
	if t.defs == nil {
		return false
	}
	if _, ok := e.Value.(string); !ok {
		return false
	}
	path := e.Path
	if t.parent != nil {
		path = resource.AttributePath{Schema: t.parent.Schema, AttributeName: t.parent.AttributeName, SubAttribute: path.AttributeName}
	}
	def, ok := t.defs.Lookup(path)
	return ok && def.Type == "string" && !def.CaseExact
}

func (t *translator) translateExpr(expr resource.FilterExpression) (bson.D, error) {
	switch e := expr.(type) {
	case *resource.AttrExpression:
		return t.translateAttrExpr(e)
	case *resource.LogicalExpression:
		return t.translateLogicalExpr(e)
	case *resource.NotExpression:
		return t.translateNotExpr(e)
	case *resource.ValuePathExpression:
		return t.translateValuePathExpr(e)
	default:
		return nil, fmt.Errorf("unsupported filter expression type %T", expr)
	}
}

const (
	mongoID        = "_id"
	mongoAnd       = "$and"
	mongoOr        = "$or"
	mongoNor       = "$nor"
	mongoNe        = "$ne"
	mongoNot       = "$not"
	mongoGt        = "$gt"
	mongoGte       = "$gte"
	mongoLt        = "$lt"
	mongoLte       = "$lte"
	mongoRegex     = "$regex"
	mongoExists    = "$exists"
	mongoElemMatch = "$elemMatch"
)

// scimFieldToMongoField translates a SCIM attribute path to the MongoDB field name.
// The SCIM "id" attribute maps to MongoDB's "_id" primary key. Sub-attributes
// (e.g. name.givenName) are represented using MongoDB's dot-notation.
func ciRegex(pattern string) bson.Regex {
	return bson.Regex{Pattern: pattern, Options: "i"}
}

func scimFieldToMongoField(path resource.AttributePath) string {
	name := path.AttributeName

	if strings.EqualFold(name, "id") && path.SubAttribute == "" && path.Schema == "" {
		return mongoID
	}
	if path.SubAttribute != "" {
		return name + "." + path.SubAttribute
	}
	return name
}

func (t *translator) translateAttrExpr(e *resource.AttrExpression) (bson.D, error) {
	if t.parent == nil && isExtensionPath(e.Path) {
		return t.translateExtensionAttr(e)
	}
	field := scimFieldToMongoField(e.Path)

	switch e.Operator {
	case resource.OpEq:
		if t.caseInsensitive(e) {
			return bson.D{{Key: field, Value: ciRegex("^" + regexp.QuoteMeta(e.Value.(string)) + "$")}}, nil
		}
		return bson.D{{Key: field, Value: e.Value}}, nil

	case resource.OpNe:
		if t.caseInsensitive(e) {
			return bson.D{{Key: field, Value: bson.D{{Key: mongoNot, Value: ciRegex("^" + regexp.QuoteMeta(e.Value.(string)) + "$")}}}}, nil
		}
		return bson.D{{Key: field, Value: bson.D{{Key: mongoNe, Value: e.Value}}}}, nil

	case resource.OpCo:
		val, _ := e.Value.(string)
		if t.caseInsensitive(e) {
			return bson.D{{Key: field, Value: ciRegex(regexp.QuoteMeta(val))}}, nil
		}
		return bson.D{{Key: field, Value: bson.D{{Key: mongoRegex, Value: ".*" + val + ".*"}}}}, nil

	case resource.OpSw:
		val, _ := e.Value.(string)
		if t.caseInsensitive(e) {
			return bson.D{{Key: field, Value: ciRegex("^" + regexp.QuoteMeta(val))}}, nil
		}
		return bson.D{{Key: field, Value: bson.D{{Key: mongoRegex, Value: "^" + val}}}}, nil

	case resource.OpEw:
		val, _ := e.Value.(string)
		if t.caseInsensitive(e) {
			return bson.D{{Key: field, Value: ciRegex(regexp.QuoteMeta(val) + "$")}}, nil
		}
		return bson.D{{Key: field, Value: bson.D{{Key: mongoRegex, Value: val + "$"}}}}, nil

	case resource.OpGt:
		return bson.D{{Key: field, Value: bson.D{{Key: mongoGt, Value: e.Value}}}}, nil

	case resource.OpGe:
		return bson.D{{Key: field, Value: bson.D{{Key: mongoGte, Value: e.Value}}}}, nil

	case resource.OpLt:
		return bson.D{{Key: field, Value: bson.D{{Key: mongoLt, Value: e.Value}}}}, nil

	case resource.OpLe:
		return bson.D{{Key: field, Value: bson.D{{Key: mongoLte, Value: e.Value}}}}, nil

	case resource.OpPr:
		return bson.D{{Key: field, Value: bson.D{
			{Key: mongoExists, Value: true},
			{Key: mongoNe, Value: nil},
		}}}, nil

	default:
		return nil, fmt.Errorf("unsupported operator %v", e.Operator)
	}
}

func (t *translator) translateLogicalExpr(e *resource.LogicalExpression) (bson.D, error) {
	left, err := t.translateExpr(e.Left)
	if err != nil {
		return nil, err
	}
	right, err := t.translateExpr(e.Right)
	if err != nil {
		return nil, err
	}

	switch e.Op {
	case resource.LogicalAnd:
		return bson.D{{Key: mongoAnd, Value: bson.A{left, right}}}, nil
	case resource.LogicalOr:
		return bson.D{{Key: mongoOr, Value: bson.A{left, right}}}, nil
	default:
		return nil, fmt.Errorf("unsupported logical operator %v", e.Op)
	}
}

// translateNotExpr maps SCIM "not" to MongoDB "$nor" with a single-element array.
// "$nor" returns documents that fail all given conditions, which is equivalent
// to logical NOT for a single condition.
func (t *translator) translateNotExpr(e *resource.NotExpression) (bson.D, error) {
	inner, err := t.translateExpr(e.Inner)
	if err != nil {
		return nil, err
	}
	return bson.D{{Key: mongoNor, Value: bson.A{inner}}}, nil
}

// translateValuePathExpr maps a SCIM value-path filter (e.g. emails[type eq "work"])
// to a MongoDB "$elemMatch" query. "$elemMatch" matches documents where at least
// one array element satisfies all conditions in the sub-filter, mirroring SCIM's
// ANY-match semantics for multi-valued attributes.
func (t *translator) translateValuePathExpr(e *resource.ValuePathExpression) (bson.D, error) {
	if isExtensionPath(e.Path) {
		return t.translateExtensionValuePath(e)
	}
	inner := &translator{defs: t.defs, parent: &e.Path}
	innerFilter, err := inner.translateExpr(e.Filter)
	if err != nil {
		return nil, err
	}
	field := e.Path.AttributeName
	return bson.D{{Key: field, Value: bson.D{{Key: mongoElemMatch, Value: innerFilter}}}}, nil
}
