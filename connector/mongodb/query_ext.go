package mongodb

import (
	"fmt"
	"regexp"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/cerberauth/scimply/resource"
)

// coreSchemaPrefix is the URN prefix of the SCIM core schemas. Attributes of
// a core schema live at the top level of a document; attributes of any other
// schema (an extension) live in a sub-document keyed by the schema URN.
const coreSchemaPrefix = "urn:ietf:params:scim:schemas:core:"

const (
	mongoInput            = "input"
	mongoExpr             = "$expr"
	mongoGetField         = "$getField"
	mongoIfNull           = "$ifNull"
	mongoEq               = "$eq"
	mongoLiteral          = "$literal"
	mongoRegexMatch       = "$regexMatch"
	mongoType             = "$type"
	mongoCond             = "$cond"
	mongoIsNumber         = "$isNumber"
	mongoIsArray          = "$isArray"
	mongoMap              = "$map"
	mongoAnyElementTrue   = "$anyElementTrue"
	extensionElemVariable = "e"
)

func isExtensionPath(path resource.AttributePath) bool {
	return path.Schema != "" && !strings.HasPrefix(strings.ToLower(path.Schema), coreSchemaPrefix)
}

// A schema URN contains dots ("...:2.0:User"), which MongoDB's dot notation
// would split into nested field names, so extension attributes cannot be
// addressed with a plain field path. They are queried with $expr and
// $getField instead, which take the field name literally.
func getField(field string, input interface{}) bson.D {
	return bson.D{{Key: mongoGetField, Value: bson.D{
		{Key: "field", Value: bson.D{{Key: mongoLiteral, Value: field}}},
		{Key: mongoInput, Value: input},
	}}}
}

// extensionOperand returns the aggregation expression for an extension
// attribute (or sub-attribute) of the document being matched.
func extensionOperand(path resource.AttributePath) interface{} {
	var operand interface{} = getField(path.Schema, "$$ROOT")
	operand = getField(path.AttributeName, operand)
	if path.SubAttribute != "" {
		operand = getField(path.SubAttribute, operand)
	}
	return operand
}

// translateExtensionAttr translates a filter on an extension attribute.
func (t *translator) translateExtensionAttr(e *resource.AttrExpression) (bson.D, error) {
	expr, err := t.attrExpr(e, extensionOperand(e.Path))
	if err != nil {
		return nil, err
	}
	return bson.D{{Key: mongoExpr, Value: expr}}, nil
}

// translateExtensionValuePath translates attr[filter] where attr belongs to an
// extension schema.
func (t *translator) translateExtensionValuePath(e *resource.ValuePathExpression) (bson.D, error) {
	inner := &translator{defs: t.defs, parent: &e.Path}
	cond, err := inner.elementExpr(e.Filter)
	if err != nil {
		return nil, err
	}
	arr := extensionOperand(e.Path)
	input := bson.D{{Key: mongoCond, Value: bson.A{bson.D{{Key: mongoIsArray, Value: arr}}, arr, bson.A{}}}}
	return bson.D{{Key: mongoExpr, Value: bson.D{{Key: mongoAnyElementTrue, Value: bson.A{
		bson.D{{Key: mongoMap, Value: bson.D{
			{Key: mongoInput, Value: input},
			{Key: "as", Value: extensionElemVariable},
			{Key: "in", Value: cond},
		}}},
	}}}}}, nil
}

// elementExpr translates a value-path sub-filter into an aggregation
// expression evaluated against the array element variable.
func (t *translator) elementExpr(expr resource.FilterExpression) (interface{}, error) {
	switch e := expr.(type) {
	case *resource.AttrExpression:
		elem := interface{}("$$" + extensionElemVariable)
		return t.attrExpr(e, getField(e.Path.AttributeName, elem))
	case *resource.LogicalExpression:
		left, err := t.elementExpr(e.Left)
		if err != nil {
			return nil, err
		}
		right, err := t.elementExpr(e.Right)
		if err != nil {
			return nil, err
		}
		op := mongoAnd
		if e.Op == resource.LogicalOr {
			op = mongoOr
		}
		return bson.D{{Key: op, Value: bson.A{left, right}}}, nil
	case *resource.NotExpression:
		inner, err := t.elementExpr(e.Inner)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: mongoNot, Value: bson.A{inner}}}, nil
	default:
		return nil, fmt.Errorf("unsupported filter expression type %T in value path", expr)
	}
}

// attrExpr builds the aggregation expression comparing operand to e's value.
func (t *translator) attrExpr(e *resource.AttrExpression, operand interface{}) (interface{}, error) {
	isString := func() interface{} {
		return bson.D{{Key: mongoEq, Value: bson.A{bson.D{{Key: mongoType, Value: operand}}, "string"}}}
	}
	// Aggregation comparison operators order values of different types (and
	// missing fields) against each other, unlike query operators: guard them.
	typed := func(cmp interface{}) interface{} {
		switch e.Value.(type) {
		case string:
			return bson.D{{Key: mongoAnd, Value: bson.A{isString(), cmp}}}
		case float64, int, int32, int64:
			return bson.D{{Key: mongoAnd, Value: bson.A{bson.D{{Key: mongoIsNumber, Value: operand}}, cmp}}}
		default:
			return cmp
		}
	}
	regexMatch := func(pattern string) interface{} {
		opts := ""
		if t.caseInsensitive(e) {
			opts = "i"
		}
		return bson.D{{Key: mongoCond, Value: bson.A{isString(),
			bson.D{{Key: mongoRegexMatch, Value: bson.D{{Key: mongoInput, Value: operand}, {Key: "regex", Value: pattern}, {Key: "options", Value: opts}}}},
			false,
		}}}
	}
	compare := func(op string) interface{} {
		return typed(bson.D{{Key: op, Value: bson.A{operand, e.Value}}})
	}
	nullSafe := bson.D{{Key: mongoIfNull, Value: bson.A{operand, nil}}}

	val, _ := e.Value.(string)
	switch e.Operator {
	case resource.OpEq:
		if _, ok := e.Value.(string); ok && t.caseInsensitive(e) {
			return regexMatch("^" + regexp.QuoteMeta(val) + "$"), nil
		}
		return bson.D{{Key: mongoEq, Value: bson.A{nullSafe, e.Value}}}, nil
	case resource.OpNe:
		if _, ok := e.Value.(string); ok && t.caseInsensitive(e) {
			return bson.D{{Key: mongoNot, Value: bson.A{regexMatch("^" + regexp.QuoteMeta(val) + "$")}}}, nil
		}
		return bson.D{{Key: mongoNe, Value: bson.A{nullSafe, e.Value}}}, nil
	case resource.OpCo:
		return regexMatch(regexp.QuoteMeta(val)), nil
	case resource.OpSw:
		return regexMatch("^" + regexp.QuoteMeta(val)), nil
	case resource.OpEw:
		return regexMatch(regexp.QuoteMeta(val) + "$"), nil
	case resource.OpGt:
		return compare(mongoGt), nil
	case resource.OpGe:
		return compare(mongoGte), nil
	case resource.OpLt:
		return compare(mongoLt), nil
	case resource.OpLe:
		return compare(mongoLte), nil
	case resource.OpPr:
		return bson.D{{Key: mongoNe, Value: bson.A{nullSafe, nil}}}, nil
	default:
		return nil, fmt.Errorf("unsupported operator %v", e.Operator)
	}
}
