package main

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// The parts of Swagger 2.0 that neo's spec uses. Decoding refuses any other keyword, so a spec that grows a construct
// the generator does not handle stops the generation instead of producing a client that quietly drops it.

type document struct {
	Swagger             string                          `json:"swagger"`
	Info                info                            `json:"info"`
	Consumes            []string                        `json:"consumes"`
	Produces            []string                        `json:"produces"`
	Tags                []tag                           `json:"tags"`
	Paths               map[string]map[string]operation `json:"paths"`
	Definitions         map[string]schema               `json:"definitions"`
	Parameters          map[string]parameter            `json:"parameters"`
	SecurityDefinitions map[string]securityScheme       `json:"securityDefinitions"`
}

type info struct {
	Title   string `json:"title"`
	Version string `json:"version"`
}

type tag struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type operation struct {
	OperationID string                `json:"operationId"`
	Summary     string                `json:"summary"`
	Description string                `json:"description"`
	Tags        []string              `json:"tags"`
	Parameters  []parameter           `json:"parameters"`
	Responses   map[string]response   `json:"responses"`
	Security    []map[string][]string `json:"security"`
}

type parameter struct {
	Ref              string  `json:"$ref"`
	Name             string  `json:"name"`
	In               string  `json:"in"`
	Description      string  `json:"description"`
	Required         bool    `json:"required"`
	Type             string  `json:"type"`
	Format           string  `json:"format"`
	Items            *schema `json:"items"`
	CollectionFormat string  `json:"collectionFormat"`
	MinLength        int     `json:"minLength"`
	MaxLength        int     `json:"maxLength"`
	Schema           *schema `json:"schema"`
}

type response struct {
	Description string            `json:"description"`
	Schema      *schema           `json:"schema"`
	Headers     map[string]header `json:"headers"`
}

type header struct {
	Description string   `json:"description"`
	Type        string   `json:"type"`
	Enum        []string `json:"enum"`
}

type schema struct {
	Ref                  string            `json:"$ref"`
	Type                 string            `json:"type"`
	Format               string            `json:"format"`
	Title                string            `json:"title"`
	Description          string            `json:"description"`
	Items                *schema           `json:"items"`
	Properties           map[string]schema `json:"properties"`
	AdditionalProperties bool              `json:"additionalProperties"`
	ReadOnly             bool              `json:"readOnly"`
}

type securityScheme struct {
	Type             string            `json:"type"`
	Description      string            `json:"description"`
	Name             string            `json:"name"`
	In               string            `json:"in"`
	Flow             string            `json:"flow"`
	AuthorizationURL string            `json:"authorizationUrl"`
	TokenURL         string            `json:"tokenUrl"`
	Scopes           map[string]string `json:"scopes"`
}

func parseSpec(b []byte) (*document, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var d document
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("the spec uses something the generator does not handle: %w", err)
	}
	if d.Swagger != "2.0" {
		return nil, fmt.Errorf("the spec is Swagger %q, not 2.0", d.Swagger)
	}
	return &d, nil
}
