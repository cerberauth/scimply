package server

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/cerberauth/scimply/protocol"
	"github.com/cerberauth/scimply/resource"
	"github.com/cerberauth/scimply/schema"
)

const (
	maxReportedValidationErrors = 5
	metaAttr                    = "meta"
	idAttr                      = "id"
)

// typeSchemas returns the core schema of a resource type and its registered
// schema extensions.
func (s *Server) typeSchemas(rt *schema.ResourceType) (core *schema.Schema, exts []*schema.Schema) {
	core, _ = s.cfg.registry.SchemaByID(rt.Schema)
	for _, ext := range rt.SchemaExtensions {
		if es, ok := s.cfg.registry.SchemaByID(ext.Schema); ok {
			exts = append(exts, es)
		}
	}
	return core, exts
}

func invalidValue(format string, args ...interface{}) *protocol.SCIMError {
	return protocol.NewSCIMError(http.StatusBadRequest, protocol.ErrTypeInvalidValue, fmt.Sprintf(format, args...))
}

func formatValidationErrors(errs []schema.ValidationError) string {
	msgs := make([]string, 0, len(errs))
	for i, e := range errs {
		if i == maxReportedValidationErrors {
			msgs = append(msgs, fmt.Sprintf("and %d more", len(errs)-i))
			break
		}
		msgs = append(msgs, fmt.Sprintf("%s: %s", e.Field, e.Message))
	}
	return strings.Join(msgs, "; ")
}

func forEachComplex(v interface{}, fn func(map[string]interface{})) {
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

// stripReadOnly removes readOnly attributes (and readOnly sub-attributes) from
// client input: RFC 7644 §3.3 and §3.5.1 require them to be ignored.
func stripReadOnly(defs []schema.Attribute, m map[string]interface{}) {
	for i := range defs {
		def := &defs[i]
		for k, v := range m {
			if !strings.EqualFold(k, def.Name) {
				continue
			}
			if def.Mutability == schema.MutabilityReadOnly {
				delete(m, k)
				continue
			}
			if def.Type == schema.TypeComplex {
				forEachComplex(v, func(sub map[string]interface{}) { stripReadOnly(def.SubAttributes, sub) })
			}
		}
	}
}

// prepareInput normalises a client-supplied resource for create or replace:
// server-managed fields are discarded, readOnly attributes are ignored and the
// "schemas" array is validated and completed.
func (s *Server) prepareInput(rt *schema.ResourceType, res *resource.Resource) *protocol.SCIMError {
	core, exts := s.typeSchemas(rt)
	if core == nil {
		return nil
	}

	res.ID = ""
	res.Meta = resource.Meta{}

	stripReadOnly(core.Attributes, res.Attributes)
	for _, ext := range exts {
		for k, v := range res.Attributes {
			if strings.EqualFold(k, ext.ID) {
				if em, ok := v.(map[string]interface{}); ok {
					stripReadOnly(ext.Attributes, em)
				}
			}
		}
	}

	if scimErr := s.checkSchemas(rt, core, exts, res); scimErr != nil {
		return scimErr
	}
	return s.validateAgainstSchemas(rt, core, exts, res)
}

// checkSchemas validates the "schemas" array against the resource type
// (RFC 7643 §3, RFC 7644 §3.12) and fills it in when the client omitted it.
func (s *Server) checkSchemas(rt *schema.ResourceType, core *schema.Schema, exts []*schema.Schema, res *resource.Resource) *protocol.SCIMError {
	present := func(id string) bool {
		for k := range res.Attributes {
			if strings.EqualFold(k, id) {
				return true
			}
		}
		return false
	}

	if len(res.Schemas) == 0 {
		res.Schemas = []string{core.ID}
		for _, ext := range exts {
			if present(ext.ID) {
				res.Schemas = append(res.Schemas, ext.ID)
			}
		}
		return nil
	}

	hasCore := false
	for _, id := range res.Schemas {
		switch {
		case strings.EqualFold(id, core.ID):
			hasCore = true
		case isExtension(exts, id):
		default:
			return invalidValue("schema %q is not valid for resource type %s", id, rt.Name)
		}
	}
	if !hasCore {
		return invalidValue("schemas must contain %s", core.ID)
	}
	for _, ext := range exts {
		if present(ext.ID) && !containsFold(res.Schemas, ext.ID) {
			res.Schemas = append(res.Schemas, ext.ID)
		}
	}
	return nil
}

func isExtension(exts []*schema.Schema, id string) bool {
	for _, ext := range exts {
		if strings.EqualFold(ext.ID, id) {
			return true
		}
	}
	return false
}

func containsFold(list []string, s string) bool {
	for _, item := range list {
		if strings.EqualFold(item, s) {
			return true
		}
	}
	return false
}

// schemaErrors validates attrs against the core schema and any extension
// objects present in them (required attributes and value types).
func (s *Server) schemaErrors(rt *schema.ResourceType, core *schema.Schema, exts []*schema.Schema, attrs map[string]interface{}) []schema.ValidationError {
	errs := schema.Validate(core, attrs)
	for _, ext := range exts {
		required := false
		for _, re := range rt.SchemaExtensions {
			if strings.EqualFold(re.Schema, ext.ID) {
				required = re.Required
			}
		}
		found := false
		for k, v := range attrs {
			if !strings.EqualFold(k, ext.ID) {
				continue
			}
			found = true
			em, ok := v.(map[string]interface{})
			if !ok {
				errs = append(errs, schema.ValidationError{Field: ext.ID, Message: "expected an object for schema extension"})
				continue
			}
			for _, e := range schema.ValidateExtension(ext, em) {
				errs = append(errs, schema.ValidationError{Field: ext.ID + ":" + e.Field, Message: e.Message})
			}
		}
		if required && !found {
			errs = append(errs, schema.ValidationError{Field: ext.ID, Message: "required schema extension is missing"})
		}
	}
	return errs
}

func (s *Server) validateAgainstSchemas(rt *schema.ResourceType, core *schema.Schema, exts []*schema.Schema, res *resource.Resource) *protocol.SCIMError {
	if errs := s.schemaErrors(rt, core, exts, res.ToMap()); len(errs) > 0 {
		return invalidValue("%s", formatValidationErrors(errs))
	}
	return nil
}

// immutableViolations lists the immutable single-valued attributes whose
// existing value differs in updated (RFC 7644 §3.5.1: 400 "mutability").
// Multi-valued attributes are skipped: their elements may be added or removed.
func immutableViolations(defs []schema.Attribute, existing, updated map[string]interface{}, prefix string) []string {
	var out []string
	for i := range defs {
		def := &defs[i]
		if def.MultiValued {
			continue
		}
		ov, nv := lookupFold(existing, def.Name), lookupFold(updated, def.Name)
		if ov == nil {
			continue
		}
		if def.Mutability == schema.MutabilityImmutable && !reflect.DeepEqual(ov, nv) {
			out = append(out, prefix+def.Name)
			continue
		}
		if def.Type == schema.TypeComplex {
			om, ok1 := ov.(map[string]interface{})
			nm, ok2 := nv.(map[string]interface{})
			if ok1 && ok2 {
				out = append(out, immutableViolations(def.SubAttributes, om, nm, prefix+def.Name+".")...)
			}
		}
	}
	return out
}

func lookupFold(m map[string]interface{}, name string) interface{} {
	if v, ok := m[name]; ok {
		return v
	}
	for k, v := range m {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return nil
}

func (s *Server) checkImmutable(core *schema.Schema, exts []*schema.Schema, existing, updated map[string]interface{}) *protocol.SCIMError {
	violations := immutableViolations(core.Attributes, existing, updated, "")
	for _, ext := range exts {
		om, ok1 := lookupFold(existing, ext.ID).(map[string]interface{})
		nm, ok2 := lookupFold(updated, ext.ID).(map[string]interface{})
		if ok1 && ok2 {
			violations = append(violations, immutableViolations(ext.Attributes, om, nm, ext.ID+":")...)
		}
	}
	if len(violations) == 0 {
		return nil
	}
	return protocol.NewSCIMError(http.StatusBadRequest, protocol.ErrTypeMutability,
		"immutable attribute cannot be changed: "+strings.Join(violations, ", "))
}

// prepareReplace validates a PUT body against the stored resource: readOnly
// values are ignored and kept as stored, and immutable values must not change.
func (s *Server) prepareReplace(rt *schema.ResourceType, existing, res *resource.Resource) *protocol.SCIMError {
	if scimErr := s.prepareInput(rt, res); scimErr != nil {
		return scimErr
	}
	core, exts := s.typeSchemas(rt)
	if core == nil {
		return nil
	}
	for i := range core.Attributes {
		def := &core.Attributes[i]
		if def.Mutability != schema.MutabilityReadOnly {
			continue
		}
		if v := lookupFold(existing.Attributes, def.Name); v != nil {
			res.Attributes[def.Name] = v
		}
	}
	return s.checkImmutable(core, exts, existing.ToMap(), res.ToMap())
}

// readOnlyTarget reports whether a PATCH path refers to a readOnly attribute
// or sub-attribute of the resource type.
func (s *Server) readOnlyTarget(rt *schema.ResourceType, core *schema.Schema, exts []*schema.Schema, attr resource.AttributePath, sub string) bool {
	name := attr.AttributeName
	if attr.Schema == "" && (strings.EqualFold(name, metaAttr) || strings.EqualFold(name, idAttr)) {
		return true
	}
	defs := core.Attributes
	if attr.Schema != "" && !strings.EqualFold(attr.Schema, core.ID) {
		defs = nil
		for _, ext := range exts {
			if strings.EqualFold(ext.ID, attr.Schema) {
				defs = ext.Attributes
			}
		}
	}
	for i := range defs {
		if !strings.EqualFold(defs[i].Name, name) {
			continue
		}
		if defs[i].Mutability == schema.MutabilityReadOnly {
			return true
		}
		if subName := firstNonEmpty(attr.SubAttribute, sub); subName != "" {
			for j := range defs[i].SubAttributes {
				sd := &defs[i].SubAttributes[j]
				if strings.EqualFold(sd.Name, subName) && sd.Mutability == schema.MutabilityReadOnly {
					return true
				}
			}
		}
	}
	return false
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// checkPatchOps rejects operations that target readOnly attributes
// (RFC 7644 §3.5.2: 400 "mutability").
func (s *Server) checkPatchOps(rt *schema.ResourceType, ops []resource.PatchOp) *protocol.SCIMError {
	core, exts := s.typeSchemas(rt)
	if core == nil {
		return nil
	}
	mutabilityErr := func(name string) *protocol.SCIMError {
		return protocol.NewSCIMError(http.StatusBadRequest, protocol.ErrTypeMutability,
			fmt.Sprintf("attribute %q is readOnly", name))
	}
	for _, op := range ops {
		if op.Path != nil {
			if s.readOnlyTarget(rt, core, exts, op.Path.Attribute, op.Path.SubAttribute) {
				return mutabilityErr(op.Path.Attribute.String())
			}
			continue
		}
		if vm, ok := op.Value.(map[string]interface{}); ok {
			for k := range vm {
				path, err := resource.ParsePath(k)
				if err != nil {
					continue
				}
				if s.readOnlyTarget(rt, core, exts, path, "") {
					return mutabilityErr(k)
				}
			}
		}
	}
	return nil
}

// validatePatchResult checks the resource a PATCH would produce: it must still
// satisfy the schema (without introducing new violations) and must not change
// immutable attributes. Errors from applying the patch itself are left to the
// store, which reports them with the proper SCIM error type.
func (s *Server) validatePatchResult(rt *schema.ResourceType, existing *resource.Resource, ops []resource.PatchOp) *protocol.SCIMError {
	core, exts := s.typeSchemas(rt)
	if core == nil {
		return nil
	}
	patched, err := resource.ApplyPatch(existing, ops)
	if err != nil {
		return nil
	}

	before := map[string]bool{}
	for _, e := range s.schemaErrors(rt, core, exts, existing.ToMap()) {
		before[e.Field+"|"+e.Message] = true
	}
	var added []schema.ValidationError
	missingRequired := false
	for _, e := range s.schemaErrors(rt, core, exts, patched.ToMap()) {
		if before[e.Field+"|"+e.Message] {
			continue
		}
		added = append(added, e)
		if strings.Contains(e.Message, "required") {
			missingRequired = true
		}
	}
	if len(added) > 0 {
		if missingRequired {
			return protocol.NewSCIMError(http.StatusBadRequest, protocol.ErrTypeMutability, formatValidationErrors(added))
		}
		return invalidValue("%s", formatValidationErrors(added))
	}
	return s.checkImmutable(core, exts, existing.ToMap(), patched.ToMap())
}
