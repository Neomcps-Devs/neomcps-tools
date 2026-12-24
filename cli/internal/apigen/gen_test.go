package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestGeneratedClientIsCurrent(t *testing.T) {
	spec, err := os.ReadFile("../../../spec/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	want, err := generate(spec)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../api/neo.gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("internal/api/neo.gen.go is not what spec/openapi.json generates: run go generate ./internal/api")
	}
	again, _ := generate(spec)
	if !bytes.Equal(again, want) {
		t.Fatal("two generations differ")
	}
}

func TestNames(t *testing.T) {
	for name, want := range map[string]string{
		"orgDomainId": "OrgDomainID", "McpServer": "MCPServer", "GetApiSpec": "GetAPISpec", "OAuthClient": "OAuthClient",
		"range.preset": "RangePreset", "Idempotency-Key": "IdempotencyKey", "faviconUrl": "FaviconURL",
		"McpToolHttp": "MCPToolHTTP", "inputSchema": "InputSchema", "afterSeq": "AfterSeq", "ID": "ID",
	} {
		if got := exported(name); got != want {
			t.Errorf("exported(%q) = %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{"orgId": "orgID", "id": "id", "slug": "slug", "memberId": "memberID"} {
		if got := unexported(name); got != want {
			t.Errorf("unexported(%q) = %q, want %q", name, got, want)
		}
	}
}

// spec is a minimal document with one operation; parts replace its pieces.
func spec(definitions, parameters string) []byte {
	return []byte(`{"swagger": "2.0", "info": {"title": "neo API", "version": "v1"},
	  "paths": {"/v1/things/{thingId}": {"get": {"operationId": "GetThing", "summary": "Gets a thing.",
	    "parameters": [` + parameters + `],
	    "responses": {"200": {"description": "ok", "schema": {"$ref": "#/definitions/Thing"}}}}}},
	  "definitions": {` + definitions + `}}`)
}

const pathParam = `{"in": "path", "name": "thingId", "required": true, "type": "string"}`

func TestGenerateAThing(t *testing.T) {
	src, err := generate(spec(`"Thing": {"type": "object", "description": "A thing of a test.",
	  "properties": {"seenAt": {"type": "string", "format": "date-time"}, "count": {"type": "string", "format": "int64"}}}`,
		pathParam+`, {"in": "query", "name": "kinds", "type": "array", "items": {"type": "string"}, "collectionFormat": "multi"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"// Thing is a thing of a test.\ntype Thing struct {",
		"Count  Int64     `json:\"count,omitzero\"`",
		"SeenAt time.Time `json:\"seenAt,omitzero\"`",
		"// GetThing gets a thing.\n//\n// GET /v1/things/{thingId}; any credential may call it.",
		"func (c *Client) GetThing(ctx context.Context, thingID string, params *GetThingParams) (*Thing, *Response, error)",
		`path, err := expand("GetThing", "/v1/things/{thingId}", thingID)`,
		`query.Add("kinds", v)`,
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("the generated code lacks %q:\n%s", want, src)
		}
	}
}

func TestGenerateRefusesWhatItDoesNotHandle(t *testing.T) {
	thing := `"Thing": {"type": "object", "properties": {"id": {"type": "string"}}}`
	for name, tc := range map[string]struct {
		spec []byte
		want string
	}{
		"unknown keyword": {spec(`"Thing": {"type": "object", "oneOf": []}`, pathParam), `unknown field "oneOf"`},
		"unknown format":  {spec(`"Thing": {"type": "object", "properties": {"n": {"type": "integer", "format": "int16"}}}`, pathParam), `format "int16"`},
		"inline object":   {spec(`"Thing": {"type": "object", "properties": {"o": {"type": "object", "properties": {"a": {"type": "string"}}}}}`, pathParam), "inline object"},
		"form parameter":  {spec(thing, pathParam+`, {"in": "formData", "name": "f", "type": "string"}`), `is in "formData"`},
		"undeclared path": {spec(thing, ""), "parameters the operation does not declare"},
		"unknown ref":     {spec(`"Thing": {"type": "object", "properties": {"o": {"$ref": "#/definitions/Other"}}}`, pathParam), "unknown reference"},
		"Swagger version": {[]byte(`{"swagger": "3.0"}`), "not 2.0"},
		"name collision":  {spec(`"Thing": {"type": "object", "properties": {"a_b": {"type": "string"}, "aB": {"type": "string"}}}`, pathParam), "are both AB"},
	} {
		_, err := generate(tc.spec)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}
