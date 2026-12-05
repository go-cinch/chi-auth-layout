package main

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

type schemaNode struct {
	types      map[string]bool
	intFormat  string
	nullable   bool
	dateTimeOK bool
	strCount   int
	properties map[string]*schemaNode
	items      *schemaNode
}

func newSchemaNode() *schemaNode {
	return &schemaNode{
		types:      make(map[string]bool),
		dateTimeOK: true,
		properties: make(map[string]*schemaNode),
	}
}

func (s *schemaNode) observe(v any) {
	if v == nil {
		s.nullable = true
		return
	}
	switch val := v.(type) {
	case bool:
		s.types["boolean"] = true
	case json.Number:
		raw := val.String()
		if !strings.ContainsAny(raw, ".eE") {
			if _, err := strconv.ParseInt(raw, 10, 64); err == nil {
				s.types["integer"] = true
				return
			}
		}
		s.types["number"] = true
	case string:
		s.types["string"] = true
		if val != "" {
			s.strCount++
			if !isRFC3339(val) {
				s.dateTimeOK = false
			}
		}
	case []any:
		s.types["array"] = true
		if s.items == nil {
			s.items = newSchemaNode()
		}
		for _, elem := range val {
			s.items.observe(elem)
		}
	case map[string]any:
		s.types["object"] = true
		for k, propVal := range val {
			child, ok := s.properties[k]
			if !ok {
				child = newSchemaNode()
				s.properties[k] = child
			}
			child.observe(propVal)
		}
	}
}

func (s *schemaNode) toOpenAPI() map[string]any {
	if len(s.types) == 0 {
		out := map[string]any{}
		if s.nullable {
			out["nullable"] = true
		}
		return out
	}

	types := make([]string, 0, len(s.types))
	for t := range s.types {
		types = append(types, t)
	}
	if s.types["integer"] && s.types["number"] {
		filtered := make([]string, 0, len(types)-1)
		for _, t := range types {
			if t != "integer" {
				filtered = append(filtered, t)
			}
		}
		types = filtered
	}
	sort.Strings(types)

	if len(types) > 1 {
		oneOf := make([]map[string]any, 0, len(types))
		for _, t := range types {
			oneOf = append(oneOf, s.renderSingleType(t))
		}
		out := map[string]any{"oneOf": oneOf}
		if s.nullable {
			out["nullable"] = true
		}
		return out
	}

	out := s.renderSingleType(types[0])
	if s.nullable {
		out["nullable"] = true
	}
	return out
}

func (s *schemaNode) renderSingleType(t string) map[string]any {
	switch t {
	case "integer":
		format := s.intFormat
		if format == "" {
			format = "int64"
		}
		return map[string]any{"type": "integer", "format": format}
	case "string":
		out := map[string]any{"type": "string"}
		if s.strCount > 0 && s.dateTimeOK {
			out["format"] = "date-time"
		}
		return out
	case "array":
		items := map[string]any{}
		if s.items != nil {
			items = s.items.toOpenAPI()
		}
		return map[string]any{"type": "array", "items": items}
	case "object":
		out := map[string]any{"type": "object"}
		if len(s.properties) > 0 {
			props := make(map[string]any, len(s.properties))
			for k, child := range s.properties {
				props[k] = child.toOpenAPI()
			}
			out["properties"] = props
		}
		return out
	default:
		return map[string]any{"type": t}
	}
}

func (idx *sourceIndex) astExprSchema(ref typeExprRef, visiting map[string]bool) map[string]any {
	if ref.expr == nil {
		return nil
	}
	nullable := false
	expr := ref.expr
	for {
		star, ok := expr.(*ast.StarExpr)
		if !ok {
			break
		}
		nullable = true
		expr = star.X
	}

	switch e := expr.(type) {
	case *ast.Ident:
		switch e.Name {
		case "bool":
			return applyNullable(map[string]any{"type": "boolean"}, nullable)
		case "int32", "uint32", "int16", "uint16", "int8", "uint8":
			return applyNullable(map[string]any{"type": "integer", "format": "int32"}, nullable)
		case "int", "int64", "uint", "uint64":
			return applyNullable(map[string]any{"type": "integer", "format": "int64"}, nullable)
		case "float32", "float64":
			return applyNullable(map[string]any{"type": "number"}, nullable)
		case "string":
			return applyNullable(map[string]any{"type": "string"}, nullable)
		case "any":
			return nil
		default:
			if ref.pkg == nil {
				return nil
			}
			underlying, ok := ref.pkg.types[e.Name]
			if !ok {
				return nil
			}
			key := ref.pkg.relSlash + "." + e.Name
			if visiting[key] {
				return map[string]any{"type": "object"}
			}
			visiting[key] = true
			defer delete(visiting, key)
			res := idx.astExprSchema(typeExprRef{
				pkg:  ref.pkg,
				file: ref.pkg.typeFiles[e.Name],
				expr: underlying,
			}, visiting)
			return applyNullable(res, nullable)
		}
	case *ast.SelectorExpr:
		alias, ok := e.X.(*ast.Ident)
		if !ok {
			return nil
		}
		if alias.Name == "time" && e.Sel.Name == "Time" {
			return applyNullable(map[string]any{"type": "string", "format": "date-time"}, nullable)
		}
		if alias.Name == "json" && e.Sel.Name == "RawMessage" {
			return nil
		}
		dep := idx.resolveDep(ref.pkg, ref.file, alias.Name)
		if dep == nil {
			return nil
		}
		underlying, ok := dep.types[e.Sel.Name]
		if !ok {
			return nil
		}
		key := dep.relSlash + "." + e.Sel.Name
		if visiting[key] {
			return map[string]any{"type": "object"}
		}
		visiting[key] = true
		defer delete(visiting, key)
		res := idx.astExprSchema(typeExprRef{
			pkg:  dep,
			file: dep.typeFiles[e.Sel.Name],
			expr: underlying,
		}, visiting)
		return applyNullable(res, nullable)
	case *ast.ArrayType:
		if ident, ok := e.Elt.(*ast.Ident); ok && (ident.Name == "byte" || ident.Name == "uint8") {
			return applyNullable(map[string]any{"type": "string", "format": "byte"}, nullable)
		}
		elem := idx.astExprSchema(typeExprRef{pkg: ref.pkg, file: ref.file, expr: e.Elt}, visiting)
		if elem == nil {
			elem = map[string]any{}
		}
		return applyNullable(map[string]any{"type": "array", "items": elem}, nullable)
	case *ast.MapType:
		kIdent, ok := e.Key.(*ast.Ident)
		if !ok || kIdent.Name != "string" {
			return nil
		}
		if vIdent, ok := e.Value.(*ast.Ident); ok && vIdent.Name == "any" {
			return nil
		}
		if _, isIface := e.Value.(*ast.InterfaceType); isIface {
			return nil
		}
		valSchema := idx.astExprSchema(typeExprRef{pkg: ref.pkg, file: ref.file, expr: e.Value}, visiting)
		if valSchema == nil {
			return applyNullable(map[string]any{"type": "object"}, nullable)
		}
		return applyNullable(map[string]any{"type": "object", "additionalProperties": valSchema}, nullable)
	case *ast.StructType:
		props := make(map[string]any)
		idx.collectASTStructFields(ref.pkg, ref.file, e, props, visiting)
		if len(props) == 0 {
			return applyNullable(map[string]any{"type": "object"}, nullable)
		}
		return applyNullable(map[string]any{"type": "object", "properties": props}, nullable)
	}
	return nil
}

func (idx *sourceIndex) collectASTStructFields(pkg *sourcePackage, file *ast.File, st *ast.StructType, props map[string]any, visiting map[string]bool) {
	if st == nil || st.Fields == nil {
		return
	}
	for _, field := range st.Fields.List {
		jsonTag := ""
		if field.Tag != nil {
			if raw, err := strconv.Unquote(field.Tag.Value); err == nil {
				jsonTag = reflect.StructTag(raw).Get("json")
			}
		}
		if jsonTag == "-" {
			continue
		}
		tagName, _, _ := strings.Cut(jsonTag, ",")
		if len(field.Names) == 0 && tagName == "" {
			idx.collectEmbeddedStructFields(pkg, file, field.Type, props, visiting)
			continue
		}
		for _, ident := range field.Names {
			if !ast.IsExported(ident.Name) {
				continue
			}
			name := tagName
			if name == "" {
				name = ident.Name
			}
			fs := idx.astExprSchema(typeExprRef{pkg: pkg, file: file, expr: field.Type}, visiting)
			if fs == nil {
				fs = map[string]any{}
			}
			props[name] = fs
		}
	}
}

func (idx *sourceIndex) collectEmbeddedStructFields(pkg *sourcePackage, file *ast.File, expr ast.Expr, props map[string]any, visiting map[string]bool) {
	for {
		star, ok := expr.(*ast.StarExpr)
		if !ok {
			break
		}
		expr = star.X
	}
	switch e := expr.(type) {
	case *ast.Ident:
		if pkg == nil {
			return
		}
		key := pkg.relSlash + "." + e.Name
		if visiting[key] {
			return
		}
		if underlying, ok := pkg.types[e.Name]; ok {
			if st, ok := underlying.(*ast.StructType); ok {
				visiting[key] = true
				idx.collectASTStructFields(pkg, pkg.typeFiles[e.Name], st, props, visiting)
				delete(visiting, key)
			}
		}
	case *ast.SelectorExpr:
		alias, ok := e.X.(*ast.Ident)
		if !ok {
			return
		}
		dep := idx.resolveDep(pkg, file, alias.Name)
		if dep == nil {
			return
		}
		key := dep.relSlash + "." + e.Sel.Name
		if visiting[key] {
			return
		}
		if underlying, ok := dep.types[e.Sel.Name]; ok {
			if st, ok := underlying.(*ast.StructType); ok {
				visiting[key] = true
				idx.collectASTStructFields(dep, dep.typeFiles[e.Sel.Name], st, props, visiting)
				delete(visiting, key)
			}
		}
	}
}

func applyNullable(schema map[string]any, nullable bool) map[string]any {
	if schema == nil {
		return nil
	}
	if nullable {
		schema["nullable"] = true
	}
	return schema
}

func mergeSchemaMaps(base, override map[string]any) map[string]any {
	if len(base) == 0 {
		return cloneMap(override)
	}
	if len(override) == 0 {
		return cloneMap(base)
	}

	baseType, _ := base["type"].(string)
	overType, _ := override["type"].(string)

	if baseType == "object" && overType == "object" {
		out := cloneMap(base)
		baseProps, _ := base["properties"].(map[string]any)
		overProps, _ := override["properties"].(map[string]any)
		if len(baseProps) > 0 || len(overProps) > 0 {
			props := make(map[string]any)
			for k, v := range baseProps {
				if vm, ok := v.(map[string]any); ok {
					props[k] = cloneMap(vm)
				} else {
					props[k] = v
				}
			}
			for k, v := range overProps {
				vm, ok := v.(map[string]any)
				if !ok {
					props[k] = v
					continue
				}
				if existing, exists := props[k].(map[string]any); exists {
					props[k] = mergeSchemaMaps(existing, vm)
				} else {
					props[k] = cloneMap(vm)
				}
			}
			out["properties"] = props
		}
		if ap, ok := override["additionalProperties"].(map[string]any); ok && len(ap) > 0 {
			if existing, ok := out["additionalProperties"].(map[string]any); ok {
				out["additionalProperties"] = mergeSchemaMaps(existing, ap)
			} else {
				out["additionalProperties"] = cloneMap(ap)
			}
		}
		if nullable, ok := override["nullable"].(bool); ok && nullable {
			out["nullable"] = true
		}
		return out
	}

	if baseType == "array" && overType == "array" {
		out := cloneMap(base)
		baseItems, _ := base["items"].(map[string]any)
		overItems, _ := override["items"].(map[string]any)
		out["items"] = mergeSchemaMaps(baseItems, overItems)
		if nullable, ok := override["nullable"].(bool); ok && nullable {
			out["nullable"] = true
		}
		return out
	}

	if overType != "" {
		out := cloneMap(override)
		if nullable, ok := base["nullable"].(bool); ok && nullable {
			out["nullable"] = true
		}
		return out
	}
	return cloneMap(base)
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		switch tv := v.(type) {
		case map[string]any:
			out[k] = cloneMap(tv)
		case []any:
			cp := make([]any, len(tv))
			for i, elem := range tv {
				if em, ok := elem.(map[string]any); ok {
					cp[i] = cloneMap(em)
				} else {
					cp[i] = elem
				}
			}
			out[k] = cp
		default:
			out[k] = v
		}
	}
	return out
}

func decodeJSONNumber(data []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	return v, true
}

func isEmptyObject(v any) bool {
	m, ok := v.(map[string]any)
	return ok && len(m) == 0
}

func isStandardErrorObject(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 2 {
		return false
	}
	_, hasCode := m["error_code"].(string)
	_, hasMsg := m["msg"].(string)
	return hasCode && hasMsg
}

func isRFC3339(s string) bool {
	if len(s) < 20 {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, s)
	return err == nil
}

func inferScalarSchema(vals []string) map[string]any {
	nonEmpty := make([]string, 0, len(vals))
	for _, v := range vals {
		if v != "" {
			nonEmpty = append(nonEmpty, v)
		}
	}
	if len(nonEmpty) == 0 {
		return map[string]any{"type": "string"}
	}
	allInt := true
	allBool := true
	for _, v := range nonEmpty {
		if _, err := strconv.ParseInt(v, 10, 64); err != nil {
			allInt = false
		}
		if v != "true" && v != "false" {
			allBool = false
		}
	}
	if allInt {
		return map[string]any{"type": "integer", "format": "int64"}
	}
	if allBool {
		return map[string]any{"type": "boolean"}
	}
	return map[string]any{"type": "string"}
}
