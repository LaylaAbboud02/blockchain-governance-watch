package api

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// The OpenAPI document (O-7, D-67) is checked against the implementation:
// the same routes, the declared security and roles, and real handler
// responses validated against the declared schemas.

func loadSpec(t *testing.T) map[string]any {
	t.Helper()
	var spec map[string]any
	if err := json.Unmarshal(openAPI, &spec); err != nil {
		t.Fatalf("openapi.json is not valid JSON: %v", err)
	}
	return spec
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

// operations returns "METHOD /path" -> operation for every operation.
func operations(spec map[string]any) map[string]map[string]any {
	ops := map[string]map[string]any{}
	for path, item := range asMap(spec["paths"]) {
		for method, op := range asMap(item) {
			ops[strings.ToUpper(method)+" "+path] = asMap(op)
		}
	}
	return ops
}

func TestOpenAPIDescribesExactlyTheImplementedRoutes(t *testing.T) {
	spec := loadSpec(t)
	if spec["openapi"] != "3.1.0" {
		t.Errorf("openapi = %v", spec["openapi"])
	}
	ops := operations(spec)
	implemented := map[string]bool{}
	err := chi.Walk(newTestAPI(t, &testCreds).handler.(chi.Routes), func(method, pattern string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		implemented[method+" "+pattern] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for k := range implemented {
		if ops[k] == nil {
			t.Errorf("%s is implemented but not in openapi.json", k)
		}
	}
	for k := range ops {
		if !implemented[k] {
			t.Errorf("%s is in openapi.json but not implemented", k)
		}
	}
}

func TestOpenAPISecurityAndRoles(t *testing.T) {
	spec := loadSpec(t)
	if scheme := asMap(asMap(asMap(spec["components"])["securitySchemes"])["basicAuth"]); scheme["type"] != "http" || scheme["scheme"] != "basic" {
		t.Errorf("basicAuth scheme %v", scheme)
	}
	roles := map[string]Role{}
	for _, r := range routes {
		roles[r.method+" "+r.pattern] = r.role
	}
	for key, op := range operations(spec) {
		responses := asMap(op["responses"])
		if key == "GET /health" {
			if sec, ok := op["security"].([]any); !ok || len(sec) != 0 || op["x-required-role"] != "public" {
				t.Errorf("GET /health must be public: %v", op["security"])
			}
			continue
		}
		sec, _ := op["security"].([]any)
		if len(sec) != 1 || asMap(sec[0])["basicAuth"] == nil {
			t.Errorf("%s: security %v, want basicAuth", key, op["security"])
		}
		if want := roles[key].String(); op["x-required-role"] != want {
			t.Errorf("%s: x-required-role %v, want %s", key, op["x-required-role"], want)
		}
		for _, code := range []string{"401", "500", "503"} {
			if responses[code] == nil {
				t.Errorf("%s: no %s response", key, code)
			}
		}
		if (roles[key] == RoleAdmin) != (responses["403"] != nil) {
			t.Errorf("%s: a 403 response must be declared exactly for admin routes", key)
		}
	}
}

// TestOpenAPIDocumentsErrorCodes: every error code a handler can answer
// with is named in that operation's response for the same status.
func TestOpenAPIDocumentsErrorCodes(t *testing.T) {
	spec := loadSpec(t)
	ops := operations(spec)
	want := map[string]map[string][]string{
		"POST /crawls":            {"400": {"invalid_request"}, "403": {"forbidden", "real_site_refused"}, "409": {"site_stopped"}},
		"POST /dlq/{id}/retry":    {"409": {"not_eligible"}, "500": {"internal_error", "retry_incomplete"}},
		"GET /crawls/{id}":        {"404": {"not_found"}},
		"GET /pages/{id}/raw":     {"404": {"not_found"}},
		"GET /search":             {"400": {"invalid_request"}},
		"GET /documents/{id}":     {"404": {"not_found"}},
		"GET /crawls/{id}/errors": {"404": {"not_found"}},
	}
	for _, r := range routes {
		if r.method+" "+r.pattern == "GET /health" {
			continue
		}
		key := r.method + " " + r.pattern
		if want[key] == nil {
			want[key] = map[string][]string{}
		}
		want[key]["401"] = append(want[key]["401"], "unauthorized")
		want[key]["503"] = append(want[key]["503"], "auth_not_configured")
		want[key]["500"] = append(want[key]["500"], "internal_error")
		if r.role == RoleAdmin {
			want[key]["403"] = append(want[key]["403"], "forbidden")
		}
	}
	for key, statuses := range want {
		for status, codes := range statuses {
			resp := asMap(asMap(ops[key]["responses"])[status])
			if ref, ok := resp["$ref"].(string); ok {
				var err error
				if resp, err = resolve(spec, ref); err != nil {
					t.Fatal(err)
				}
			}
			desc, _ := resp["description"].(string)
			for _, code := range codes {
				if !strings.Contains(desc, code) {
					t.Errorf("%s %s does not document code %s: %q", key, status, code, desc)
				}
			}
		}
	}
	if info, _ := asMap(spec["info"])["description"].(string); !strings.Contains(info, "only local fixture sites") {
		t.Error("the API description does not state the local-only crawl submission")
	}
}

func TestOpenAPIReferencesResolve(t *testing.T) {
	spec := loadSpec(t)
	var walk func(v any, at string)
	walk = func(v any, at string) {
		switch x := v.(type) {
		case map[string]any:
			if ref, ok := x["$ref"].(string); ok {
				if _, err := resolve(spec, ref); err != nil {
					t.Errorf("%s: %v", at, err)
				}
			}
			for k, c := range x {
				walk(c, at+"/"+k)
			}
		case []any:
			for i, c := range x {
				walk(c, at+"/"+strconv.Itoa(i))
			}
		}
	}
	walk(spec, "#")
}

func resolve(spec map[string]any, ref string) (map[string]any, error) {
	if !strings.HasPrefix(ref, "#/") {
		return nil, fmt.Errorf("non-local $ref %q", ref)
	}
	var cur any = spec
	for _, part := range strings.Split(ref[2:], "/") {
		cur = asMap(cur)[part]
		if cur == nil {
			return nil, fmt.Errorf("unresolved $ref %q", ref)
		}
	}
	return asMap(cur), nil
}

// validate checks a decoded JSON value against a JSON Schema subset (the
// one openapi.json uses): $ref, allOf, oneOf, type (with "null"), enum,
// required, properties, additionalProperties, items, minimum, pattern-free
// strings. An object property the schema does not list is an error, so the
// document has to describe every field the API sends.
func validate(spec, schema map[string]any, v any, at string) []string {
	if ref, ok := schema["$ref"].(string); ok {
		target, err := resolve(spec, ref)
		if err != nil {
			return []string{at + ": " + err.Error()}
		}
		return validate(spec, target, v, at)
	}
	var errs []string
	if all, ok := schema["allOf"].([]any); ok {
		props := map[string]any{}
		for _, s := range all {
			sub := asMap(s)
			if ref, ok := sub["$ref"].(string); ok {
				sub, _ = resolve(spec, ref)
			}
			for k, p := range asMap(sub["properties"]) {
				props[k] = p
			}
			for _, r := range anySlice(sub["required"]) {
				if _, ok := asMap(v)[r.(string)]; !ok {
					errs = append(errs, fmt.Sprintf("%s: missing required %q", at, r))
				}
			}
		}
		return append(errs, checkProperties(spec, props, nil, v, at)...)
	}
	if one, ok := schema["oneOf"].([]any); ok {
		for _, s := range one {
			if len(validate(spec, asMap(s), v, at)) == 0 {
				return nil
			}
		}
		return []string{fmt.Sprintf("%s: %v matches none of oneOf", at, v)}
	}
	if t, ok := schema["type"]; ok && !typeMatches(t, v) {
		return []string{fmt.Sprintf("%s: %T %v is not of type %v", at, v, v, t)}
	}
	if enum, ok := schema["enum"].([]any); ok && v != nil && !slices.Contains(enum, v) {
		errs = append(errs, fmt.Sprintf("%s: %v not in enum %v", at, v, enum))
	}
	if minimum, ok := schema["minimum"].(float64); ok {
		if n, isNum := v.(float64); isNum && n < minimum {
			errs = append(errs, fmt.Sprintf("%s: %v below minimum %v", at, n, minimum))
		}
	}
	switch x := v.(type) {
	case map[string]any:
		for _, r := range anySlice(schema["required"]) {
			if _, ok := x[r.(string)]; !ok {
				errs = append(errs, fmt.Sprintf("%s: missing required %q", at, r))
			}
		}
		if props, ok := schema["properties"].(map[string]any); ok {
			errs = append(errs, checkProperties(spec, props, asMap(schema["additionalProperties"]), v, at)...)
		} else if add := asMap(schema["additionalProperties"]); add != nil {
			for k, c := range x {
				errs = append(errs, validate(spec, add, c, at+"."+k)...)
			}
		}
	case []any:
		if items := asMap(schema["items"]); items != nil {
			for i, c := range x {
				errs = append(errs, validate(spec, items, c, fmt.Sprintf("%s[%d]", at, i))...)
			}
		}
	}
	return errs
}

func checkProperties(spec, props, additional map[string]any, v any, at string) []string {
	var errs []string
	for k, c := range asMap(v) {
		p, ok := props[k]
		switch {
		case ok:
			errs = append(errs, validate(spec, asMap(p), c, at+"."+k)...)
		case additional != nil:
			errs = append(errs, validate(spec, additional, c, at+"."+k)...)
		default:
			errs = append(errs, fmt.Sprintf("%s: property %q is not in the schema", at, k))
		}
	}
	return errs
}

func anySlice(v any) []any { s, _ := v.([]any); return s }

func typeMatches(t, v any) bool {
	types := anySlice(t)
	if s, ok := t.(string); ok {
		types = []any{s}
	}
	for _, typ := range types {
		switch typ {
		case "null":
			if v == nil {
				return true
			}
		case "object":
			if _, ok := v.(map[string]any); ok {
				return true
			}
		case "array":
			if _, ok := v.([]any); ok {
				return true
			}
		case "string":
			if _, ok := v.(string); ok {
				return true
			}
		case "boolean":
			if _, ok := v.(bool); ok {
				return true
			}
		case "number":
			if _, ok := v.(float64); ok {
				return true
			}
		case "integer":
			if n, ok := v.(float64); ok && n == math.Trunc(n) {
				return true
			}
		}
	}
	return false
}

// responseSchema returns the schema of one documented response.
func responseSchema(t *testing.T, spec map[string]any, key, code string) map[string]any {
	t.Helper()
	op := operations(spec)[key]
	resp := asMap(asMap(op["responses"])[code])
	if ref, ok := resp["$ref"].(string); ok {
		var err error
		if resp, err = resolve(spec, ref); err != nil {
			t.Fatal(err)
		}
	}
	schema := asMap(asMap(asMap(resp["content"])["application/json"])["schema"])
	if schema == nil {
		t.Fatalf("%s: no JSON schema for %s", key, code)
	}
	return schema
}

// TestHandlerResponsesMatchTheSpec runs every endpoint and validates its
// success response, and a sample of error responses, against openapi.json.
func TestHandlerResponsesMatchTheSpec(t *testing.T) {
	spec := loadSpec(t)
	a := newTestAPI(t, &testCreds)
	a.store.fetch = store.StoredFetch{ID: 3, PageID: 1, PageURL: "u", Site: "bips-fixtures", StatusCode: 200,
		Body: []byte("<p>x</p>"), Fetches: 1, BodyFetchID: 3}
	a.store.hits = []store.SearchHit{{PageID: 1, URL: "u", Site: "bips", Version: 1, LatestVersion: 1, Title: "t",
		TitleHeadline: "t", Headline: "a b"}}

	check := func(key, code string, rec interface{ Result() *http.Response }, body []byte) {
		t.Helper()
		var v any
		if err := json.Unmarshal(body, &v); err != nil {
			t.Errorf("%s %s: invalid JSON: %v", key, code, err)
			return
		}
		for _, e := range validate(spec, responseSchema(t, spec, key, code), v, key) {
			t.Error(e)
		}
	}
	for _, r := range routes {
		if r.pattern == "/openapi.json" {
			continue
		}
		key := r.method + " " + r.pattern
		rec := a.asAdmin(t, r.method, r.target, r.body)
		code := strconv.Itoa(rec.Code)
		if r.pattern == "/ask/{id}/events" { // an event stream, not JSON
			if code != "200" || rec.Header().Get("Content-Type") != "text/event-stream" {
				t.Errorf("%s: %s %v", key, code, rec.Header())
			}
			continue
		}
		if r.pattern == "/dlq/{id}/retry" {
			// The fake DLQ entry is a bips.dev job: refused (409) by design;
			// the success body is checked in the end-to-end test.
			if code != "409" {
				t.Errorf("%s: %s, want 409", key, code)
			}
		} else if code != "200" && code != "201" {
			t.Errorf("%s: status %s %s", key, code, rec.Body)
			continue
		}
		check(key, code, rec, rec.Body.Bytes())
	}
	a.store.stopped = true // GET /crawls/{id} and GET /sites then include site_stop
	if rec := a.asViewer(t, "GET", "/crawls/7", ""); rec.Code == http.StatusOK {
		check("GET /crawls/{id}", "200", rec, rec.Body.Bytes())
	}
	if rec := a.asViewer(t, "GET", "/sites", ""); rec.Code == http.StatusOK {
		check("GET /sites", "200", rec, rec.Body.Bytes())
	}
	health := a.do(t, "GET", "/health", "", "", "")
	check("GET /health", "200", health, health.Body.Bytes())
	a.store.pingErr = fmt.Errorf("down")
	health = a.do(t, "GET", "/health", "", "", "")
	check("GET /health", "503", health, health.Body.Bytes())

	// Error bodies.
	for _, c := range []struct{ key, code, target, user string }{
		{"GET /crawls/{id}", "401", "/crawls/1", ""},
		{"GET /dlq", "403", "/dlq", "viewer"},
		{"GET /documents/{id}", "404", "/documents/404", "viewer"},
		{"GET /search", "400", "/search", "viewer"},
	} {
		var rec = a.do(t, "GET", c.target, "", "", "")
		if c.user == "viewer" {
			rec = a.asViewer(t, "GET", c.target, "")
		}
		if strconv.Itoa(rec.Code) != c.code {
			t.Errorf("%s: %d, want %s", c.target, rec.Code, c.code)
		}
		check(c.key, c.code, rec, rec.Body.Bytes())
	}
}

func TestOpenAPIIsServedToViewers(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	rec := a.asViewer(t, "GET", "/openapi.json", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" || rec.Body.String() != string(openAPI) {
		t.Errorf("status %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

// TestSchemaValidatorCatchesMismatches: the validator above fails on an
// undocumented field, a missing required field and a wrong type, so the
// passing response checks are meaningful.
func TestSchemaValidatorCatchesMismatches(t *testing.T) {
	spec := loadSpec(t)
	segment := map[string]any{"$ref": "#/components/schemas/Segment"}
	for name, v := range map[string]any{
		"undocumented field": map[string]any{"text": "a", "match": true, "html": "<b>a</b>"},
		"missing required":   map[string]any{"text": "a"},
		"wrong type":         map[string]any{"text": "a", "match": "yes"},
		"not an object":      []any{},
	} {
		if errs := validate(spec, segment, v, name); len(errs) == 0 {
			t.Errorf("%s: no error", name)
		}
	}
	if errs := validate(spec, segment, map[string]any{"text": "a", "match": false}, "valid"); len(errs) != 0 {
		t.Errorf("valid segment: %v", errs)
	}
}
