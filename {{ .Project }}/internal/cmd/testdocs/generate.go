package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/knadh/koanf/v2"

	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/genfile"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
)

type trafficRecord struct {
	Kind           string              `json:"kind,omitempty"`
	Tag            string              `json:"tag"`
	Module         string              `json:"module"`
	PathConfigKey  string              `json:"path_config_key,omitempty"`
	Public         bool                `json:"public,omitempty"`
	Idempotent     bool                `json:"idempotent,omitempty"`
	Method         string              `json:"method"`
	Path           string              `json:"path"`
	HandlerFunc    string              `json:"handler_func,omitempty"`
	HandlerFile    string              `json:"handler_file,omitempty"`
	HandlerLine    int                 `json:"handler_line,omitempty"`
	PathParams     map[string]string   `json:"path_params,omitempty"`
	Query          map[string][]string `json:"query,omitempty"`
	ReqHeaders     map[string]string   `json:"req_headers,omitempty"`
	HasBearer      bool                `json:"has_bearer,omitempty"`
	ReqCT          string              `json:"req_ct,omitempty"`
	ReqBody        string              `json:"req_body,omitempty"`
	ReqTypeSchema  map[string]any      `json:"req_type_schema,omitempty"`
	Status         int                 `json:"status,omitempty"`
	RespCT         string              `json:"resp_ct,omitempty"`
	RespHeaders    map[string]string   `json:"resp_headers,omitempty"`
	RespBody       string              `json:"resp_body,omitempty"`
	RespTypeSchema map[string]any      `json:"resp_type_schema,omitempty"`
}

type opKey struct {
	path   string
	method string
}

type operationObs struct {
	tag               string
	module            string
	handlerFunc       string
	handlerFile       string
	handlerLine       int
	hasStaticHandler  bool
	public            bool
	idempotent        bool
	hasBearer         bool
	hasTraffic        bool
	staticPathParams  map[string]map[string]any
	pathParamValid    map[string][]string
	pathParamFallback map[string][]string
	staticQueryParams map[string]map[string]any
	query2xx          map[string][]string
	queryValid        map[string][]string
	queryFallback     map[string][]string
	reqHeaders        map[string]bool
	reqTypeSchema     map[string]any
	reqBodyValidCT    string
	reqBodyValid      *schemaNode
	reqBodyFallbackCT string
	reqBodyFallback   *schemaNode
	responses         map[int]*responseObs
}

type responseObs struct {
	contentType string
	typeSchema  map[string]any
	jsonSchema  *schemaNode
	isErrorResp bool
	nonError    bool
	hasBody     bool
	headers     map[string]bool
}

type configMeta struct {
	values   *koanf.Koanf
	servers  []map[string]any
	paging   pagination.Limits
	prefixes map[string]string
}

func run(inputDir, sourceDir, configDir, output, title string) error {
	records, err := loadRecords(inputDir)
	if err != nil {
		return err
	}
	cfgMeta, err := loadConfigMeta(configDir)
	if err != nil {
		return err
	}
	sourceIdx := loadSourceIndex(sourceDir)
	doc, err := buildOpenAPI(records, sourceIdx, cfgMeta, title)
	if err != nil {
		return err
	}
	rendered := renderYAMLDocument(doc)
	return genfile.Write(output, []byte(rendered))
}

func loadRecords(dir string) ([]trafficRecord, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read input dir: %w", err)
	}
	var records []trafficRecord
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var rec trafficRecord
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				continue
			}
			records = append(records, rec)
		}
		if err := scanner.Err(); err != nil {
			_ = f.Close()
			return nil, err
		}
		_ = f.Close()
	}
	return records, nil
}

func loadConfigMeta(configDir string) (*configMeta, error) {
	values, _, err := config.LoadValues(configDir)
	if err != nil {
		return nil, err
	}

	var docsCfg struct {
		Servers []struct {
			URL         *string `koanf:"url"`
			Description *string `koanf:"description"`
		} `koanf:"servers"`
	}
	if values.Exists("http.docs") {
		if err := values.Unmarshal("http.docs", &docsCfg); err != nil {
			return nil, fmt.Errorf("decode http.docs configuration: %w", err)
		}
	}
	servers := make([]map[string]any, 0, len(docsCfg.Servers))
	for _, item := range docsCfg.Servers {
		entry := map[string]any{}
		if item.URL != nil {
			entry["url"] = *item.URL
		}
		if item.Description != nil {
			entry["description"] = *item.Description
		}
		if len(entry) > 0 {
			servers = append(servers, entry)
		}
	}

	var pagingCfg struct {
		MaxP int `koanf:"maxP"`
		MaxS int `koanf:"maxS"`
	}
	if values.Exists("pagination") {
		if err := values.Unmarshal("pagination", &pagingCfg); err != nil {
			return nil, fmt.Errorf("decode pagination configuration: %w", err)
		}
	}
	limits, err := pagination.New(pagingCfg.MaxP, pagingCfg.MaxS)
	if err != nil {
		return nil, err
	}

	return &configMeta{
		values:   values,
		servers:  servers,
		paging:   limits,
		prefixes: make(map[string]string),
	}, nil
}

func (c *configMeta) resolvePathPrefix(key string) (string, error) {
	if c == nil || c.values == nil {
		return "", nil
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", nil
	}
	if prefix, ok := c.prefixes[key]; ok {
		return prefix, nil
	}
	if raw := c.values.Get(key); raw != nil {
		if _, ok := raw.(string); !ok {
			return "", fmt.Errorf("%s must be a string", key)
		}
	}
	prefix, err := config.NormalizeHTTPPath(c.values.String(key))
	if err != nil {
		return "", err
	}
	c.prefixes[key] = prefix
	return prefix, nil
}

func isIgnoredDocPath(p string) bool {
	return p == "" || strings.Contains(p, "*") || strings.HasPrefix(p, "/docs") ||
		strings.Contains(p, "/testing/") || strings.HasSuffix(p, "/testing")
}

func buildOpenAPI(records []trafficRecord, sourceIdx *sourceIndex, cfgMeta *configMeta, title string) (map[string]any, error) {
	ops := make(map[opKey]*operationObs)

	for _, rec := range records {
		method := strings.ToUpper(strings.TrimSpace(rec.Method))
		if method == "" || method == http.MethodOptions || method == http.MethodHead {
			continue
		}
		p := rec.Path
		if rec.PathConfigKey != "" {
			prefix, err := cfgMeta.resolvePathPrefix(rec.PathConfigKey)
			if err != nil {
				return nil, err
			}
			if prefix != "" {
				p = joinPath(prefix, p)
			}
		}
		p = normalizePath(p)
		if isIgnoredDocPath(p) {
			continue
		}
		key := opKey{path: p, method: method}
		obs, ok := ops[key]
		if !ok {
			obs = &operationObs{
				tag:               titleTag(rec.Tag),
				module:            rec.Module,
				public:            rec.Public,
				idempotent:        rec.Idempotent,
				staticPathParams:  make(map[string]map[string]any),
				pathParamValid:    make(map[string][]string),
				pathParamFallback: make(map[string][]string),
				staticQueryParams: make(map[string]map[string]any),
				query2xx:          make(map[string][]string),
				queryValid:        make(map[string][]string),
				queryFallback:     make(map[string][]string),
				reqHeaders:        make(map[string]bool),
				responses:         make(map[int]*responseObs),
			}
			ops[key] = obs
		}
		if rec.Public {
			obs.public = true
		}
		if rec.Idempotent {
			obs.idempotent = true
		}
		if rec.HandlerFunc != "" && obs.handlerFunc == "" {
			obs.handlerFunc = rec.HandlerFunc
			obs.handlerFile = rec.HandlerFile
			obs.handlerLine = rec.HandlerLine
		}
		for k := range rec.ReqHeaders {
			if !ignoredRequestHeaders[strings.ToLower(k)] {
				obs.reqHeaders[k] = true
			}
		}
		if rec.Kind == "route" {
			continue
		}

		obs.hasTraffic = true
		if rec.HasBearer {
			obs.hasBearer = true
		}
		if len(rec.ReqTypeSchema) > 0 {
			obs.reqTypeSchema = mergeSchemaMaps(obs.reqTypeSchema, rec.ReqTypeSchema)
		}

		is2xx := rec.Status >= 200 && rec.Status < 300
		isValidInput := rec.Status != http.StatusBadRequest && rec.Status != http.StatusRequestEntityTooLarge && rec.Status != http.StatusUnsupportedMediaType

		for k, v := range rec.PathParams {
			if isValidInput {
				obs.pathParamValid[k] = append(obs.pathParamValid[k], v)
			} else {
				obs.pathParamFallback[k] = append(obs.pathParamFallback[k], v)
			}
		}

		for k, vals := range rec.Query {
			if is2xx {
				obs.query2xx[k] = append(obs.query2xx[k], vals...)
			} else if isValidInput {
				obs.queryValid[k] = append(obs.queryValid[k], vals...)
			} else {
				obs.queryFallback[k] = append(obs.queryFallback[k], vals...)
			}
		}

		if strings.TrimSpace(rec.ReqBody) != "" {
			if val, ok := decodeJSONNumber([]byte(rec.ReqBody)); ok {
				ct := rec.ReqCT
				if ct == "" {
					ct = "application/json"
				}
				if isValidInput {
					obs.reqBodyValidCT = ct
					if obs.reqBodyValid == nil {
						obs.reqBodyValid = newSchemaNode()
					}
					obs.reqBodyValid.observe(val)
				} else if !isEmptyObject(val) {
					obs.reqBodyFallbackCT = ct
					if obs.reqBodyFallback == nil {
						obs.reqBodyFallback = newSchemaNode()
					}
					obs.reqBodyFallback.observe(val)
				}
			}
		}

		status := rec.Status
		if status == 0 {
			status = http.StatusOK
		}
		resp := obs.ensureResp(status)
		for k := range rec.RespHeaders {
			resp.headers[k] = true
		}
		if len(rec.RespTypeSchema) > 0 {
			resp.hasBody = true
			resp.nonError = true
			if resp.contentType == "" {
				resp.contentType = "application/json"
			}
			resp.typeSchema = mergeSchemaMaps(resp.typeSchema, rec.RespTypeSchema)
		}
		bodyTrim := strings.TrimSpace(rec.RespBody)
		if bodyTrim != "" {
			resp.hasBody = true
			if resp.contentType == "" && rec.RespCT != "" {
				resp.contentType = rec.RespCT
			}
			if val, ok := decodeJSONNumber([]byte(bodyTrim)); ok {
				if resp.contentType == "" {
					resp.contentType = "application/json"
				}
				if status >= 400 && isStandardErrorObject(val) {
					resp.isErrorResp = true
				} else {
					resp.nonError = true
					if resp.jsonSchema == nil {
						resp.jsonSchema = newSchemaNode()
					}
					resp.jsonSchema.observe(val)
				}
			}
		}
	}

	// Enrich operations from static Go handler AST & type structure (zero-annotation).
	for _, obs := range ops {
		if obs.handlerFunc == "" && obs.handlerFile == "" {
			continue
		}
		target := sourceIdx.findHandler(obs.handlerFunc, obs.handlerFile, obs.handlerLine)
		static := sourceIdx.analyzeHandler(target)
		if static == nil {
			continue
		}
		obs.hasStaticHandler = true
		for k, schema := range static.queryParams {
			obs.staticQueryParams[k] = schema
		}
		for k, schema := range static.pathParams {
			obs.staticPathParams[k] = schema
		}
		for h := range static.reqHeaders {
			obs.reqHeaders[h] = true
		}
		if len(static.reqBodySchema) > 0 {
			obs.reqTypeSchema = mergeSchemaMaps(static.reqBodySchema, obs.reqTypeSchema)
		}
		for code, sr := range static.responses {
			resp := obs.ensureResp(code)
			for h := range sr.headers {
				resp.headers[h] = true
			}
			if sr.hasBody {
				resp.hasBody = true
				if resp.contentType == "" && sr.contentType != "" {
					resp.contentType = sr.contentType
				}
				if sr.isError {
					resp.isErrorResp = true
				} else if len(sr.schema) > 0 {
					resp.nonError = true
					resp.typeSchema = mergeSchemaMaps(sr.schema, resp.typeSchema)
				}
			}
		}
	}

	sortedKeys := make([]opKey, 0, len(ops))
	for k := range ops {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Slice(sortedKeys, func(i, j int) bool {
		if sortedKeys[i].path != sortedKeys[j].path {
			return sortedKeys[i].path < sortedKeys[j].path
		}
		return sortedKeys[i].method < sortedKeys[j].method
	})

	// Deterministically share observed schemas, error responses, and fallback queries
	// across sibling routes bound to the exact same method value (-fm).
	shared200 := make(map[string]*responseObs)
	sharedErrors := make(map[string]map[int]bool)
	sharedQueries := make(map[string]map[string][]string)
	for _, k := range sortedKeys {
		obs := ops[k]
		if !strings.HasSuffix(obs.handlerFunc, "-fm") {
			continue
		}
		if r200, ok := obs.responses[http.StatusOK]; ok && r200.hasBody && r200.nonError {
			if r200.jsonSchema != nil || len(r200.typeSchema) > 0 {
				prev := shared200[obs.handlerFunc]
				if prev == nil {
					shared200[obs.handlerFunc] = &responseObs{
						contentType: r200.contentType,
						typeSchema:  cloneMap(r200.typeSchema),
						jsonSchema:  r200.jsonSchema,
						nonError:    true,
						hasBody:     true,
						headers:     cloneBoolMap(r200.headers),
					}
				} else {
					if prev.contentType == "" {
						prev.contentType = r200.contentType
					}
					prev.typeSchema = mergeSchemaMaps(prev.typeSchema, r200.typeSchema)
					if prev.jsonSchema == nil && r200.jsonSchema != nil {
						prev.jsonSchema = r200.jsonSchema
					}
					for h := range r200.headers {
						prev.headers[h] = true
					}
				}
			}
		}
		for code, r := range obs.responses {
			if code >= 400 && r.isErrorResp && !r.nonError {
				if sharedErrors[obs.handlerFunc] == nil {
					sharedErrors[obs.handlerFunc] = make(map[int]bool)
				}
				sharedErrors[obs.handlerFunc][code] = true
			}
		}
		if _, ok := sharedQueries[obs.handlerFunc]; !ok {
			qSrc := obs.query2xx
			if len(qSrc) == 0 {
				qSrc = obs.queryValid
			}
			if len(qSrc) == 0 {
				qSrc = obs.queryFallback
			}
			if len(qSrc) > 0 {
				sharedQueries[obs.handlerFunc] = qSrc
			}
		}
	}
	for _, k := range sortedKeys {
		obs := ops[k]
		if !strings.HasSuffix(obs.handlerFunc, "-fm") {
			continue
		}
		if donor, ok := shared200[obs.handlerFunc]; ok {
			r200 := obs.ensureResp(http.StatusOK)
			if r200.jsonSchema == nil && len(r200.typeSchema) == 0 {
				r200.hasBody = true
				r200.nonError = true
				if r200.contentType == "" {
					r200.contentType = donor.contentType
				}
				r200.typeSchema = cloneMap(donor.typeSchema)
				r200.jsonSchema = donor.jsonSchema
				for h := range donor.headers {
					r200.headers[h] = true
				}
			}
		}
		if !obs.hasTraffic {
			for code := range sharedErrors[obs.handlerFunc] {
				if _, exists := obs.responses[code]; !exists {
					er := obs.ensureResp(code)
					er.hasBody = true
					er.contentType = "application/json"
					er.isErrorResp = true
				}
			}
			if !obs.hasStaticHandler && len(obs.query2xx) == 0 && len(obs.queryValid) == 0 && len(obs.queryFallback) == 0 {
				if qDonor, ok := sharedQueries[obs.handlerFunc]; ok {
					for qk, vals := range qDonor {
						obs.queryFallback[qk] = append([]string(nil), vals...)
					}
				}
			}
		}
	}

	paths := make(map[string]any)
	usedErrorSchema := false
	usedBearerAuth := false

	pathList := make([]string, 0)
	seenPaths := make(map[string]bool)
	for k := range ops {
		if !seenPaths[k.path] {
			seenPaths[k.path] = true
			pathList = append(pathList, k.path)
		}
	}
	sort.Strings(pathList)

	methodOrder := []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	for _, p := range pathList {
		pathItem := make(map[string]any)
		for _, m := range methodOrder {
			obs, ok := ops[opKey{path: p, method: m}]
			if !ok {
				continue
			}
			opMap, errUsed, authUsed := renderOperation(p, m, obs, cfgMeta.paging)
			if errUsed {
				usedErrorSchema = true
			}
			if authUsed {
				usedBearerAuth = true
			}
			pathItem[strings.ToLower(m)] = opMap
		}
		if len(pathItem) > 0 {
			paths[p] = pathItem
		}
	}

	components := make(map[string]any)
	if usedErrorSchema {
		components["schemas"] = map[string]any{
			"ErrorResponse": map[string]any{
				"type":     "object",
				"required": []string{"error_code", "msg"},
				"properties": map[string]any{
					"error_code": map[string]any{"type": "string"},
					"msg":        map[string]any{"type": "string"},
				},
			},
		}
	}
	if usedBearerAuth {
		components["securitySchemes"] = map[string]any{
			"bearerAuth": map[string]any{
				"type":         "http",
				"scheme":       "bearer",
				"bearerFormat": "JWT",
			},
		}
	}

	doc := map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":   title,
			"version": "1.0.0",
		},
		"servers": cfgMeta.servers,
		"paths":   paths,
	}
	if len(components) > 0 {
		doc["components"] = components
	}
	return doc, nil
}

func (obs *operationObs) ensureResp(code int) *responseObs {
	r, ok := obs.responses[code]
	if !ok {
		r = &responseObs{headers: make(map[string]bool)}
		obs.responses[code] = r
	}
	return r
}

func cloneBoolMap(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func renderOperation(path, method string, obs *operationObs, paging pagination.Limits) (map[string]any, bool, bool) {
	op := map[string]any{
		"summary":     method + " " + path,
		"operationId": buildOperationID(method, path),
		"tags":        []string{obs.tag},
	}

	authRequired := !obs.public && !isPublicPath(path)
	if obs.hasBearer || authRequired {
		op["security"] = []map[string]any{
			{"bearerAuth": []any{}},
		}
		authRequired = true
	}

	var params []map[string]any
	for _, name := range extractPathParamNames(path) {
		var schema map[string]any
		if st, ok := obs.staticPathParams[name]; ok {
			schema = cloneMap(st)
		} else {
			vals := obs.pathParamValid[name]
			if len(vals) == 0 {
				vals = obs.pathParamFallback[name]
			}
			schema = inferScalarSchema(vals)
		}
		params = append(params, map[string]any{
			"name":     name,
			"in":       "path",
			"required": true,
			"schema":   schema,
		})
	}

	mergedQueries := make(map[string]map[string]any)
	if obs.hasStaticHandler {
		for k, schema := range obs.staticQueryParams {
			mergedQueries[k] = cloneMap(schema)
		}
	} else {
		queryTraffic := obs.query2xx
		if len(queryTraffic) == 0 {
			queryTraffic = obs.queryValid
		}
		if len(queryTraffic) == 0 {
			queryTraffic = obs.queryFallback
		}
		for k, vals := range queryTraffic {
			mergedQueries[k] = inferScalarSchema(vals)
		}
	}
	queryNames := make([]string, 0, len(mergedQueries))
	for k := range mergedQueries {
		queryNames = append(queryNames, k)
	}
	sort.Strings(queryNames)
	for _, name := range queryNames {
		schema := mergedQueries[name]
		if method == http.MethodGet && (name == "p" || name == "s") && schema["type"] == "integer" {
			schema["x-pagination"] = name
			if name == "p" {
				schema["default"] = 1
				schema["description"] = fmt.Sprintf("Values outside 1..%d return an empty list.", paging.MaxP)
			} else {
				schema["default"] = int(paging.DefaultSize())
				schema["description"] = fmt.Sprintf("Values outside 1..%d return an empty list.", paging.MaxS)
			}
		}
		params = append(params, map[string]any{
			"name":   name,
			"in":     "query",
			"schema": schema,
		})
	}

	headerNames := make([]string, 0, len(obs.reqHeaders))
	for k := range obs.reqHeaders {
		headerNames = append(headerNames, k)
	}
	if obs.idempotent && method == http.MethodPost && !obs.reqHeaders["X-Idempotent"] {
		headerNames = append(headerNames, "X-Idempotent")
	}
	sort.Strings(headerNames)
	for _, name := range headerNames {
		params = append(params, map[string]any{
			"name":   name,
			"in":     "header",
			"schema": map[string]any{"type": "string"},
		})
	}
	if len(params) > 0 {
		op["parameters"] = params
	}

	var reqFinalSchema map[string]any
	reqCT := obs.reqBodyValidCT
	if obs.reqBodyValid != nil {
		reqFinalSchema = obs.reqBodyValid.toOpenAPI()
	} else if obs.reqBodyFallback != nil {
		reqFinalSchema = obs.reqBodyFallback.toOpenAPI()
		reqCT = obs.reqBodyFallbackCT
	}
	if len(obs.reqTypeSchema) > 0 {
		reqFinalSchema = mergeSchemaMaps(reqFinalSchema, obs.reqTypeSchema)
	}
	if len(reqFinalSchema) > 0 && method != http.MethodGet && method != http.MethodHead {
		if reqCT == "" {
			reqCT = "application/json"
		}
		op["requestBody"] = map[string]any{
			"required": true,
			"content": map[string]any{
				reqCT: map[string]any{
					"schema": reqFinalSchema,
				},
			},
		}
	}

	statuses := make([]int, 0, len(obs.responses))
	for code := range obs.responses {
		statuses = append(statuses, code)
	}
	sort.Ints(statuses)

	usedErrorSchema := false
	responses := make(map[string]any, len(statuses))
	if len(statuses) == 0 {
		responses["200"] = map[string]any{"description": "OK"}
	}
	for _, code := range statuses {
		r := obs.responses[code]
		desc := http.StatusText(code)
		if desc == "" {
			desc = "Response"
		}
		entry := map[string]any{"description": desc}
		if len(r.headers) > 0 {
			hdrNames := make([]string, 0, len(r.headers))
			for h := range r.headers {
				hdrNames = append(hdrNames, h)
			}
			sort.Strings(hdrNames)
			hdrMap := make(map[string]any, len(hdrNames))
			for _, h := range hdrNames {
				hdrMap[h] = map[string]any{
					"schema": map[string]any{"type": "string"},
				}
			}
			entry["headers"] = hdrMap
		}
		if r.hasBody {
			ct := r.contentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			if r.isErrorResp && !r.nonError {
				usedErrorSchema = true
				entry["content"] = map[string]any{
					"application/json": map[string]any{
						"schema": map[string]any{"$ref": "#/components/schemas/ErrorResponse"},
					},
				}
			} else if len(r.typeSchema) > 0 || r.jsonSchema != nil {
				var merged map[string]any
				if r.jsonSchema != nil {
					merged = r.jsonSchema.toOpenAPI()
				}
				if len(r.typeSchema) > 0 {
					merged = mergeSchemaMaps(merged, r.typeSchema)
				}
				entry["content"] = map[string]any{
					ct: map[string]any{
						"schema": merged,
					},
				}
			} else {
				entry["content"] = map[string]any{
					ct: map[string]any{
						"schema": map[string]any{"type": "string"},
					},
				}
			}
		}
		responses[strconv.Itoa(code)] = entry
	}
	op["responses"] = responses
	return op, usedErrorSchema, authRequired
}

func extractPathParamNames(p string) []string {
	var names []string
	for {
		start := strings.IndexByte(p, '{')
		if start < 0 {
			return names
		}
		p = p[start+1:]
		end := strings.IndexByte(p, '}')
		if end < 0 {
			return names
		}
		names = append(names, p[:end])
		p = p[end+1:]
	}
}

func isPublicPath(p string) bool {
	return strings.Contains(p, "/pub/") || strings.HasSuffix(p, "/pub") || p == "/healthz"
}

func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
	}
	return p
}

func joinPath(base, child string) string {
	base = normalizePath(base)
	child = normalizePath(child)
	if base == "" || base == "/" {
		return child
	}
	if child == "" || child == "/" {
		return base
	}
	if strings.HasPrefix(child, base+"/") || child == base {
		return child
	}
	return base + child
}

func titleTag(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return "Default"
	}
	r := []rune(tag)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

func buildOperationID(method, p string) string {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	var b strings.Builder
	b.WriteString(strings.ToLower(method))
	for _, part := range parts {
		if part == "" {
			continue
		}
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			b.WriteString("By")
			part = strings.Trim(part, "{}")
		}
		for _, word := range strings.FieldsFunc(part, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}) {
			if word == "" {
				continue
			}
			runes := []rune(word)
			runes[0] = unicode.ToUpper(runes[0])
			b.WriteString(string(runes))
		}
	}
	return b.String()
}
