package main

import (
	"go/ast"
	"go/token"
	"net/http"
	"strings"
)

type staticObs struct {
	queryParams   map[string]map[string]any
	pathParams    map[string]map[string]any
	reqHeaders    map[string]bool
	reqBodySchema map[string]any
	responses     map[int]*staticRespObs
}

type staticRespObs struct {
	contentType string
	schema      map[string]any
	isError     bool
	hasBody     bool
	headers     map[string]bool
}

type callScope struct {
	pkg        *sourcePackage
	file       *ast.File
	recvName   string
	recvType   string
	queryVars  map[string]bool
	constArgs  map[string]string
	strVars    map[string][]string
	keyHints   map[string]string
	queryReads map[string]string
	pathReads  map[string]string
	localTypes map[string]typeExprRef
	intVars    map[string]int
}

var httpStatusByName = map[string]int{
	"StatusOK":                    http.StatusOK,
	"StatusCreated":               http.StatusCreated,
	"StatusAccepted":              http.StatusAccepted,
	"StatusNoContent":             http.StatusNoContent,
	"StatusBadRequest":            http.StatusBadRequest,
	"StatusUnauthorized":          http.StatusUnauthorized,
	"StatusForbidden":             http.StatusForbidden,
	"StatusNotFound":              http.StatusNotFound,
	"StatusMethodNotAllowed":      http.StatusMethodNotAllowed,
	"StatusConflict":              http.StatusConflict,
	"StatusRequestEntityTooLarge": http.StatusRequestEntityTooLarge,
	"StatusUnsupportedMediaType":  http.StatusUnsupportedMediaType,
	"StatusUnprocessableEntity":   http.StatusUnprocessableEntity,
	"StatusTooManyRequests":       http.StatusTooManyRequests,
	"StatusInternalServerError":   http.StatusInternalServerError,
	"StatusBadGateway":            http.StatusBadGateway,
	"StatusServiceUnavailable":    http.StatusServiceUnavailable,
	"StatusGatewayTimeout":        http.StatusGatewayTimeout,
}

var ignoredRequestHeaders = map[string]bool{
	"authorization":        true,
	"content-type":         true,
	"content-length":       true,
	"accept":               true,
	"accept-language":      true,
	"user-agent":           true,
	"x-forwarded-for":      true,
	"x-real-ip":            true,
	"x-verified-client-ip": true,
	"x-cache-hit":          true,
}

func (idx *sourceIndex) analyzeHandler(target *handlerTarget) *staticObs {
	if idx == nil || target == nil || target.body == nil {
		return nil
	}
	out := &staticObs{
		queryParams: make(map[string]map[string]any),
		pathParams:  make(map[string]map[string]any),
		reqHeaders:  make(map[string]bool),
		responses:   make(map[int]*staticRespObs),
	}
	scope := newCallScope(target.pkg, target.file, target.recvName, target.recvType, target.fnType)
	visited := make(map[string]bool)
	idx.walkBlock(out, scope, target.body.List, 0, visited)
	return out
}

func newCallScope(pkg *sourcePackage, file *ast.File, recvName, recvType string, fnType *ast.FuncType) *callScope {
	sc := &callScope{
		pkg:        pkg,
		file:       file,
		recvName:   recvName,
		recvType:   recvType,
		queryVars:  make(map[string]bool),
		constArgs:  make(map[string]string),
		strVars:    make(map[string][]string),
		keyHints:   make(map[string]string),
		queryReads: make(map[string]string),
		pathReads:  make(map[string]string),
		localTypes: make(map[string]typeExprRef),
		intVars:    make(map[string]int),
	}
	if fnType != nil && fnType.Params != nil {
		for _, field := range fnType.Params.List {
			isQuery := isURLValuesType(field.Type)
			for _, n := range field.Names {
				if isQuery {
					sc.queryVars[n.Name] = true
				}
				sc.localTypes[n.Name] = typeExprRef{pkg: pkg, file: file, expr: field.Type}
			}
		}
	}
	return sc
}

func (sc *callScope) clone() *callScope {
	cp := &callScope{
		pkg:        sc.pkg,
		file:       sc.file,
		recvName:   sc.recvName,
		recvType:   sc.recvType,
		queryVars:  make(map[string]bool, len(sc.queryVars)),
		constArgs:  make(map[string]string, len(sc.constArgs)),
		strVars:    make(map[string][]string, len(sc.strVars)),
		keyHints:   make(map[string]string, len(sc.keyHints)),
		queryReads: make(map[string]string, len(sc.queryReads)),
		pathReads:  make(map[string]string, len(sc.pathReads)),
		localTypes: make(map[string]typeExprRef, len(sc.localTypes)),
		intVars:    make(map[string]int, len(sc.intVars)),
	}
	for k, v := range sc.queryVars {
		cp.queryVars[k] = v
	}
	for k, v := range sc.constArgs {
		cp.constArgs[k] = v
	}
	for k, v := range sc.strVars {
		cp.strVars[k] = append([]string(nil), v...)
	}
	for k, v := range sc.keyHints {
		cp.keyHints[k] = v
	}
	for k, v := range sc.queryReads {
		cp.queryReads[k] = v
	}
	for k, v := range sc.pathReads {
		cp.pathReads[k] = v
	}
	for k, v := range sc.localTypes {
		cp.localTypes[k] = v
	}
	for k, v := range sc.intVars {
		cp.intVars[k] = v
	}
	return cp
}

func (idx *sourceIndex) walkBlock(out *staticObs, sc *callScope, stmts []ast.Stmt, depth int, visited map[string]bool) {
	for _, stmt := range stmts {
		idx.walkStmt(out, sc, stmt, depth, visited)
	}
}

func (idx *sourceIndex) walkStmt(out *staticObs, sc *callScope, stmt ast.Stmt, depth int, visited map[string]bool) {
	if stmt == nil {
		return
	}
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		idx.walkBlock(out, sc, s.List, depth, visited)
	case *ast.DeclStmt:
		gd, ok := s.Decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			return
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if vs.Type != nil {
					sc.localTypes[name.Name] = typeExprRef{pkg: sc.pkg, file: sc.file, expr: vs.Type}
				}
				if i < len(vs.Values) {
					idx.recordVarAssignment(out, sc, name.Name, vs.Values[i], depth, visited)
				}
			}
		}
	case *ast.AssignStmt:
		for _, rhs := range s.Rhs {
			idx.walkExpr(out, sc, rhs, depth, visited)
		}
		if len(s.Rhs) == 1 && len(s.Lhs) >= 1 {
			if call, ok := s.Rhs[0].(*ast.CallExpr); ok {
				results := idx.resolveCallResults(sc, call)
				for i, lhs := range s.Lhs {
					ident, ok := lhs.(*ast.Ident)
					if !ok || ident.Name == "_" {
						continue
					}
					if i == 0 && isQueryValuesCall(call) {
						sc.queryVars[ident.Name] = true
					}
					if i == 0 {
						if qName := idx.extractQueryAccess(out, sc, call); qName != "" {
							sc.queryReads[ident.Name] = qName
						}
						if pName := idx.extractURLParamCall(call); pName != "" {
							sc.pathReads[ident.Name] = pName
						}
					}
					if i < len(results) {
						sc.localTypes[ident.Name] = results[i]
					}
				}
				return
			}
		}
		for i, lhs := range s.Lhs {
			ident, ok := lhs.(*ast.Ident)
			if !ok || ident.Name == "_" || i >= len(s.Rhs) {
				continue
			}
			idx.recordVarAssignment(out, sc, ident.Name, s.Rhs[i], depth, visited)
		}
	case *ast.IfStmt:
		branchScope := sc.clone()
		if s.Init != nil {
			idx.walkStmt(out, branchScope, s.Init, depth, visited)
		}
		if known, val := evalConstStringCond(branchScope, s.Cond); known {
			if val {
				idx.walkBlock(out, sc, s.Body.List, depth, visited)
			} else if s.Else != nil {
				idx.walkStmt(out, sc, s.Else, depth, visited)
			}
			return
		}
		idx.walkExpr(out, branchScope, s.Cond, depth, visited)
		thenScope := branchScope.clone()
		idx.walkBlock(out, thenScope, s.Body.List, depth, visited)
		if s.Else != nil {
			elseScope := branchScope.clone()
			idx.walkStmt(out, elseScope, s.Else, depth, visited)
		}
	case *ast.RangeStmt:
		idx.walkExpr(out, sc, s.X, depth, visited)
		loopScope := sc.clone()
		if keys, hint := idx.extractRangeKeys(sc, s.X); len(keys) > 0 {
			var targetIdent *ast.Ident
			if comp, ok := s.X.(*ast.CompositeLit); ok {
				if _, isMap := comp.Type.(*ast.MapType); isMap {
					targetIdent, _ = s.Key.(*ast.Ident)
				} else {
					targetIdent, _ = s.Value.(*ast.Ident)
				}
			}
			if targetIdent != nil && targetIdent.Name != "_" {
				loopScope.strVars[targetIdent.Name] = keys
				if hint != "" {
					loopScope.keyHints[targetIdent.Name] = hint
				}
			}
		}
		idx.walkBlock(out, loopScope, s.Body.List, depth, visited)
	case *ast.ForStmt:
		loopScope := sc.clone()
		if s.Init != nil {
			idx.walkStmt(out, loopScope, s.Init, depth, visited)
		}
		if s.Cond != nil {
			idx.walkExpr(out, loopScope, s.Cond, depth, visited)
		}
		if s.Post != nil {
			idx.walkStmt(out, loopScope, s.Post, depth, visited)
		}
		idx.walkBlock(out, loopScope, s.Body.List, depth, visited)
	case *ast.SwitchStmt:
		swScope := sc.clone()
		if s.Init != nil {
			idx.walkStmt(out, swScope, s.Init, depth, visited)
		}
		if s.Tag != nil {
			idx.walkExpr(out, swScope, s.Tag, depth, visited)
		}
		for _, bodyStmt := range s.Body.List {
			if cc, ok := bodyStmt.(*ast.CaseClause); ok {
				for _, e := range cc.List {
					idx.walkExpr(out, swScope, e, depth, visited)
				}
				caseScope := swScope.clone()
				idx.walkBlock(out, caseScope, cc.Body, depth, visited)
			}
		}
	case *ast.TypeSwitchStmt:
		for _, bodyStmt := range s.Body.List {
			if cc, ok := bodyStmt.(*ast.CaseClause); ok {
				caseScope := sc.clone()
				idx.walkBlock(out, caseScope, cc.Body, depth, visited)
			}
		}
	case *ast.ExprStmt:
		idx.walkExpr(out, sc, s.X, depth, visited)
	case *ast.ReturnStmt:
		for _, r := range s.Results {
			idx.walkExpr(out, sc, r, depth, visited)
		}
	case *ast.DeferStmt:
		idx.walkExpr(out, sc, s.Call, depth, visited)
	}
}

func (idx *sourceIndex) recordVarAssignment(out *staticObs, sc *callScope, name string, rhs ast.Expr, depth int, visited map[string]bool) {
	if isQueryValuesCall(rhs) {
		sc.queryVars[name] = true
	}
	if qName := idx.extractQueryAccess(out, sc, rhs); qName != "" {
		sc.queryReads[name] = qName
	}
	if pName := idx.extractURLParamCall(rhs); pName != "" {
		sc.pathReads[name] = pName
	}
	if s, ok := idx.resolveConstString(sc.pkg, sc.file, rhs); ok {
		sc.strVars[name] = []string{s}
	} else if call, ok := rhs.(*ast.CallExpr); ok && selectorName(call.Fun) == "TrimSpace" && len(call.Args) == 1 {
		if qName := idx.extractQueryAccess(out, sc, call.Args[0]); qName != "" {
			sc.queryReads[name] = qName
		}
		if pName := idx.extractURLParamCall(call.Args[0]); pName != "" {
			sc.pathReads[name] = pName
		}
	}
	if code := resolveStatusExpr(rhs, sc.intVars); code != 0 {
		sc.intVars[name] = code
	}
	if ref, ok := idx.inferExprTypeRef(sc, rhs); ok {
		sc.localTypes[name] = ref
	}
}

func (idx *sourceIndex) walkExpr(out *staticObs, sc *callScope, expr ast.Expr, depth int, visited map[string]bool) {
	if expr == nil {
		return
	}
	ast.Inspect(expr, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		if _, isClosure := n.(*ast.FuncLit); isClosure {
			return false
		}
		if idxExpr, ok := n.(*ast.IndexExpr); ok {
			_ = idx.extractQueryAccess(out, sc, idxExpr)
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		_ = idx.extractQueryAccess(out, sc, call)
		idx.inspectCall(out, sc, call, depth, visited)
		return true
	})
}

func (idx *sourceIndex) inspectCall(out *staticObs, sc *callScope, call *ast.CallExpr, depth int, visited map[string]bool) {
	fnName := selectorName(call.Fun)
	switch fnName {
	case "ParseFields":
		if len(call.Args) >= 1 && sc.isQueryArg(call.Args[0]) {
			out.ensureQueryParam("f", map[string]any{"type": "string"})
		}
	case "ParseInt", "Atoi", "ParseBool":
		if len(call.Args) >= 1 {
			schema := map[string]any{"type": "integer", "format": "int64"}
			if fnName == "ParseBool" {
				schema = map[string]any{"type": "boolean"}
			} else if fnName == "Atoi" {
				schema = map[string]any{"type": "integer", "format": "int32"}
			} else if len(call.Args) == 3 {
				if lit, ok := call.Args[2].(*ast.BasicLit); ok && lit.Value == "32" {
					schema = map[string]any{"type": "integer", "format": "int32"}
				}
			}
			for _, qKey := range idx.resolveQueryParamTargets(out, sc, call.Args[0]) {
				out.queryParams[qKey] = cloneMap(schema)
			}
			if pKey := idx.resolvePathParamTarget(sc, call.Args[0]); pKey != "" {
				out.pathParams[pKey] = cloneMap(schema)
			}
		}
	case "DecodeJSON":
		if len(call.Args) >= 3 {
			target := stripAddr(call.Args[2])
			if isNewAnyCall(target) {
				return
			}
			if ref, ok := idx.inferExprTypeRef(sc, target); ok {
				if schema := idx.astExprSchema(ref, map[string]bool{}); len(schema) > 0 {
					out.reqBodySchema = mergeSchemaMaps(out.reqBodySchema, schema)
				}
			}
		}
	case "WriteOK":
		resp := out.ensureResponse(http.StatusOK)
		if len(call.Args) >= 2 {
			resp.hasBody = true
			resp.contentType = "application/json"
			if ref, ok := idx.inferExprTypeRef(sc, call.Args[1]); ok {
				if schema := idx.astExprSchema(ref, map[string]bool{}); len(schema) > 0 {
					resp.schema = mergeSchemaMaps(resp.schema, schema)
				}
			}
		}
	case "WriteNoContent":
		_ = out.ensureResponse(http.StatusNoContent)
	case "WriteError":
		if len(call.Args) >= 3 {
			offset := 0
			if len(call.Args) == 4 {
				offset = 1
			}
			if code := resolveStatusExpr(call.Args[1+offset], sc.intVars); code != 0 {
				resp := out.ensureResponse(code)
				resp.hasBody = true
				resp.contentType = "application/json"
				resp.isError = true
			}
		}
	case "WriteHTTPSecurityError":
		for _, code := range []int{400, 401, 403, 429, 500, 503} {
			resp := out.ensureResponse(code)
			resp.hasBody = true
			resp.contentType = "application/json"
			resp.isError = true
		}
	case "WriteJSON":
		if len(call.Args) >= 3 {
			code := resolveStatusExpr(call.Args[1], sc.intVars)
			if code != 0 {
				resp := out.ensureResponse(code)
				resp.hasBody = true
				resp.contentType = "application/json"
				if ref, ok := idx.inferExprTypeRef(sc, call.Args[2]); ok {
					if schema := idx.astExprSchema(ref, map[string]bool{}); len(schema) > 0 {
						if code >= 400 && isErrorLikeSchema(schema) {
							resp.isError = true
						} else {
							resp.schema = mergeSchemaMaps(resp.schema, schema)
						}
					}
				}
			}
		}
	case "Get", "Values":
		if len(call.Args) == 1 && isRequestHeaderExpr(call.Fun) {
			if hdr, ok := idx.resolveConstString(sc.pkg, sc.file, call.Args[0]); ok && hdr != "" {
				if !ignoredRequestHeaders[strings.ToLower(hdr)] {
					out.reqHeaders[hdr] = true
				}
			}
		}
	case "Set":
		if len(call.Args) == 2 && isResponseHeaderExpr(call.Fun) {
			if hdr, ok := idx.resolveConstString(sc.pkg, sc.file, call.Args[0]); ok {
				lower := strings.ToLower(hdr)
				if lower == "content-type" {
					if ct, ok := idx.resolveConstString(sc.pkg, sc.file, call.Args[1]); ok && strings.HasPrefix(ct, "text/csv") {
						resp := out.ensureResponse(http.StatusOK)
						resp.hasBody = true
						resp.contentType = "text/csv"
						resp.schema = map[string]any{"type": "string"}
					}
				} else if strings.HasPrefix(lower, "x-") || lower == "content-disposition" || lower == "cache-control" || lower == "retry-after" {
					resp := out.ensureResponse(http.StatusOK)
					resp.headers[hdr] = true
				}
			}
		}
	}

	if depth >= 4 || sc.pkg == nil {
		return
	}
	callee := idx.resolveSamePkgCallee(sc, call.Fun)
	if callee == nil || callee.decl.Body == nil {
		return
	}
	visitKey := sc.pkg.relSlash + ":" + callee.recvType + "." + callee.name
	if visited[visitKey] {
		return
	}
	visited[visitKey] = true
	defer delete(visited, visitKey)

	childScope := newCallScope(sc.pkg, callee.file, callee.recvName, callee.recvType, callee.decl.Type)
	if callee.decl.Type.Params != nil {
		argIdx := 0
		for _, field := range callee.decl.Type.Params.List {
			for _, pName := range field.Names {
				if argIdx < len(call.Args) {
					arg := call.Args[argIdx]
					if sc.isQueryArg(arg) {
						childScope.queryVars[pName.Name] = true
					}
					if s, ok := idx.resolveArgString(sc, arg); ok {
						childScope.constArgs[pName.Name] = s
						childScope.strVars[pName.Name] = []string{s}
					}
					if ref, ok := idx.inferExprTypeRef(sc, arg); ok {
						childScope.localTypes[pName.Name] = ref
					}
				}
				argIdx++
			}
		}
	}
	idx.walkBlock(out, childScope, callee.decl.Body.List, depth+1, visited)
}

func (out *staticObs) ensureQueryParam(name string, schema map[string]any) {
	if name == "" {
		return
	}
	if existing, ok := out.queryParams[name]; ok {
		if existing["type"] == "string" && schema["type"] != "string" {
			out.queryParams[name] = cloneMap(schema)
		}
		return
	}
	out.queryParams[name] = cloneMap(schema)
}

func (out *staticObs) ensureResponse(code int) *staticRespObs {
	r, ok := out.responses[code]
	if !ok {
		r = &staticRespObs{headers: make(map[string]bool)}
		out.responses[code] = r
	}
	return r
}

func (sc *callScope) isQueryArg(expr ast.Expr) bool {
	if ident, ok := expr.(*ast.Ident); ok && sc.queryVars[ident.Name] {
		return true
	}
	return isQueryValuesCall(expr)
}

func (idx *sourceIndex) extractQueryAccess(out *staticObs, sc *callScope, expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.IndexExpr:
		if ident, ok := e.X.(*ast.Ident); ok && sc.queryVars[ident.Name] {
			keys, hint := idx.resolveKeyStrings(sc, e.Index)
			schema := map[string]any{"type": "string"}
			if hint == "int32" || hint == "int64" {
				schema = map[string]any{"type": "integer", "format": hint}
			}
			for _, k := range keys {
				out.ensureQueryParam(k, schema)
			}
			if len(keys) == 1 {
				return keys[0]
			}
		}
	case *ast.CallExpr:
		sel, ok := e.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Get" || len(e.Args) != 1 {
			return ""
		}
		if !sc.isQueryArg(sel.X) {
			return ""
		}
		keys, hint := idx.resolveKeyStrings(sc, e.Args[0])
		schema := map[string]any{"type": "string"}
		if hint == "int32" || hint == "int64" {
			schema = map[string]any{"type": "integer", "format": hint}
		}
		for _, k := range keys {
			out.ensureQueryParam(k, schema)
		}
		if len(keys) == 1 {
			return keys[0]
		}
	}
	return ""
}

func (idx *sourceIndex) resolveKeyStrings(sc *callScope, expr ast.Expr) ([]string, string) {
	if s, ok := idx.resolveConstString(sc.pkg, sc.file, expr); ok && s != "" {
		return []string{s}, ""
	}
	if ident, ok := expr.(*ast.Ident); ok {
		return sc.strVars[ident.Name], sc.keyHints[ident.Name]
	}
	return nil, ""
}

func (idx *sourceIndex) resolveQueryParamTargets(out *staticObs, sc *callScope, expr ast.Expr) []string {
	if call, ok := expr.(*ast.CallExpr); ok && selectorName(call.Fun) == "TrimSpace" && len(call.Args) == 1 {
		expr = call.Args[0]
	}
	if k := idx.extractQueryAccess(out, sc, expr); k != "" {
		return []string{k}
	}
	switch e := expr.(type) {
	case *ast.Ident:
		if k := sc.queryReads[e.Name]; k != "" {
			return []string{k}
		}
	case *ast.IndexExpr:
		if ident, ok := e.X.(*ast.Ident); ok {
			if k := sc.queryReads[ident.Name]; k != "" {
				return []string{k}
			}
		}
		if idxIdent, ok := e.X.(*ast.Ident); ok && sc.queryVars[idxIdent.Name] {
			keys, _ := idx.resolveKeyStrings(sc, e.Index)
			return keys
		}
	}
	return nil
}

func (idx *sourceIndex) extractURLParamCall(expr ast.Expr) string {
	call, ok := expr.(*ast.CallExpr)
	if !ok || selectorName(call.Fun) != "URLParam" || len(call.Args) != 2 {
		return ""
	}
	s, _ := idx.resolveConstString(nil, nil, call.Args[1])
	return s
}

func (idx *sourceIndex) resolvePathParamTarget(sc *callScope, expr ast.Expr) string {
	if call, ok := expr.(*ast.CallExpr); ok && selectorName(call.Fun) == "TrimSpace" && len(call.Args) == 1 {
		expr = call.Args[0]
	}
	if p := idx.extractURLParamCall(expr); p != "" {
		return p
	}
	if ident, ok := expr.(*ast.Ident); ok {
		return sc.pathReads[ident.Name]
	}
	return ""
}

func (idx *sourceIndex) extractRangeKeys(sc *callScope, expr ast.Expr) ([]string, string) {
	comp, ok := expr.(*ast.CompositeLit)
	if !ok {
		return nil, ""
	}
	var keys []string
	var hint string
	switch t := comp.Type.(type) {
	case *ast.ArrayType:
		for _, elt := range comp.Elts {
			if s, ok := idx.resolveConstString(sc.pkg, sc.file, elt); ok && s != "" {
				keys = append(keys, s)
			}
		}
	case *ast.MapType:
		valName := baseTypeName(t.Value)
		if valName == "int64" {
			hint = "int64"
		} else if valName == "int32" {
			hint = "int32"
		}
		for _, elt := range comp.Elts {
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				if s, ok := idx.resolveConstString(sc.pkg, sc.file, kv.Key); ok && s != "" {
					keys = append(keys, s)
				}
			}
		}
	}
	return keys, hint
}

func (idx *sourceIndex) resolveSamePkgCallee(sc *callScope, fun ast.Expr) *funcInfo {
	switch f := fun.(type) {
	case *ast.Ident:
		return sc.pkg.funcs[f.Name]
	case *ast.SelectorExpr:
		if recv, ok := f.X.(*ast.Ident); ok && sc.recvName != "" && recv.Name == sc.recvName && sc.recvType != "" {
			return sc.pkg.methods[sc.recvType+"."+f.Sel.Name]
		}
	}
	return nil
}

func (idx *sourceIndex) resolveCallResults(sc *callScope, call *ast.CallExpr) []typeExprRef {
	var fn *funcInfo
	var fnPkg *sourcePackage
	switch f := call.Fun.(type) {
	case *ast.Ident:
		fn = sc.pkg.funcs[f.Name]
		fnPkg = sc.pkg
	case *ast.SelectorExpr:
		switch x := f.X.(type) {
		case *ast.Ident:
			if sc.recvName != "" && x.Name == sc.recvName && sc.recvType != "" {
				fn = sc.pkg.methods[sc.recvType+"."+f.Sel.Name]
				fnPkg = sc.pkg
			} else if dep := idx.resolveDep(sc.pkg, sc.file, x.Name); dep != nil {
				fn = dep.funcs[f.Sel.Name]
				fnPkg = dep
			} else if ref, ok := sc.localTypes[x.Name]; ok {
				tPkg, tName := idx.resolveNamedTypeOwner(ref)
				if tPkg != nil && tName != "" {
					fn = tPkg.methods[tName+"."+f.Sel.Name]
					fnPkg = tPkg
				}
			}
		case *ast.SelectorExpr:
			if recv, ok := x.X.(*ast.Ident); ok && sc.recvName != "" && recv.Name == sc.recvName && sc.recvType != "" {
				if fields, ok := sc.pkg.structFields[sc.recvType]; ok {
					if fieldRef, ok := fields[x.Sel.Name]; ok {
						tPkg, tName := idx.resolveNamedTypeOwner(fieldRef)
						if tPkg != nil && tName != "" {
							fn = tPkg.methods[tName+"."+f.Sel.Name]
							fnPkg = tPkg
						}
					}
				}
			}
		}
	}
	if fn == nil || fn.decl.Type.Results == nil {
		return nil
	}
	var out []typeExprRef
	for _, field := range fn.decl.Type.Results.List {
		count := len(field.Names)
		if count == 0 {
			count = 1
		}
		for range count {
			out = append(out, typeExprRef{pkg: fnPkg, file: fn.file, expr: field.Type})
		}
	}
	return out
}

func (idx *sourceIndex) resolveNamedTypeOwner(ref typeExprRef) (*sourcePackage, string) {
	expr := ref.expr
	for {
		star, ok := expr.(*ast.StarExpr)
		if !ok {
			break
		}
		expr = star.X
	}
	switch e := expr.(type) {
	case *ast.Ident:
		return ref.pkg, e.Name
	case *ast.SelectorExpr:
		if alias, ok := e.X.(*ast.Ident); ok {
			if dep := idx.resolveDep(ref.pkg, ref.file, alias.Name); dep != nil {
				return dep, e.Sel.Name
			}
		}
	}
	return nil, ""
}

func (idx *sourceIndex) inferExprTypeRef(sc *callScope, expr ast.Expr) (typeExprRef, bool) {
	expr = stripAddr(expr)
	switch e := expr.(type) {
	case *ast.Ident:
		ref, ok := sc.localTypes[e.Name]
		return ref, ok
	case *ast.CompositeLit:
		if e.Type != nil {
			return typeExprRef{pkg: sc.pkg, file: sc.file, expr: e.Type}, true
		}
	case *ast.CallExpr:
		if ident, ok := e.Fun.(*ast.Ident); ok && ident.Name == "new" && len(e.Args) == 1 {
			return typeExprRef{pkg: sc.pkg, file: sc.file, expr: e.Args[0]}, true
		}
		results := idx.resolveCallResults(sc, e)
		if len(results) > 0 {
			return results[0], true
		}
	}
	return typeExprRef{}, false
}

func (idx *sourceIndex) resolveArgString(sc *callScope, expr ast.Expr) (string, bool) {
	if s, ok := idx.resolveConstString(sc.pkg, sc.file, expr); ok {
		return s, true
	}
	if ident, ok := expr.(*ast.Ident); ok {
		if v, ok := sc.constArgs[ident.Name]; ok {
			return v, true
		}
		if vals := sc.strVars[ident.Name]; len(vals) == 1 {
			return vals[0], true
		}
	}
	return "", false
}

func evalConstStringCond(sc *callScope, cond ast.Expr) (bool, bool) {
	bin, ok := cond.(*ast.BinaryExpr)
	if !ok || (bin.Op != token.EQL && bin.Op != token.NEQ) {
		return false, false
	}
	ident, ok := bin.X.(*ast.Ident)
	if !ok {
		return false, false
	}
	known, hasKnown := sc.constArgs[ident.Name]
	if !hasKnown {
		return false, false
	}
	lit, ok := bin.Y.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false, false
	}
	cmp := strings.Trim(lit.Value, `"`)
	if bin.Op == token.EQL {
		return true, known == cmp
	}
	return true, known != cmp
}

func isURLValuesType(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Values" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "url"
}

func isQueryValuesCall(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if sel.Sel.Name == "ParseQuery" {
		pkg, ok := sel.X.(*ast.Ident)
		return ok && pkg.Name == "url"
	}
	if sel.Sel.Name == "Query" && len(call.Args) == 0 {
		inner, ok := sel.X.(*ast.SelectorExpr)
		return ok && inner.Sel.Name == "URL"
	}
	return false
}

func isRequestHeaderExpr(fun ast.Expr) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	hdrSel, ok := sel.X.(*ast.SelectorExpr)
	return ok && hdrSel.Sel.Name == "Header"
}

func isResponseHeaderExpr(fun ast.Expr) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	call, ok := sel.X.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	hdrSel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && hdrSel.Sel.Name == "Header"
}

func stripAddr(expr ast.Expr) ast.Expr {
	if u, ok := expr.(*ast.UnaryExpr); ok && u.Op == token.AND {
		return u.X
	}
	return expr
}

func isNewAnyCall(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	fn, ok := call.Fun.(*ast.Ident)
	if !ok || fn.Name != "new" {
		return false
	}
	arg, ok := call.Args[0].(*ast.Ident)
	return ok && arg.Name == "any"
}

func selectorName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	default:
		return ""
	}
}

func resolveStatusExpr(expr ast.Expr, intVars map[string]int) int {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind == token.INT {
			var v int
			for _, ch := range e.Value {
				if ch < '0' || ch > '9' {
					return 0
				}
				v = v*10 + int(ch-'0')
			}
			return v
		}
	case *ast.SelectorExpr:
		if pkg, ok := e.X.(*ast.Ident); ok && pkg.Name == "http" {
			return httpStatusByName[e.Sel.Name]
		}
	case *ast.Ident:
		if v, ok := httpStatusByName[e.Name]; ok {
			return v
		}
		if intVars != nil {
			return intVars[e.Name]
		}
	}
	return 0
}

func isErrorLikeSchema(schema map[string]any) bool {
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		return false
	}
	_, hasCode := props["error_code"]
	_, hasMsg := props["msg"]
	return hasCode && hasMsg && len(props) == 2
}
