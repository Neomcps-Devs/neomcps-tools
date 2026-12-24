package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/api"
)

func (c *cli) apiCmd() *cobra.Command {
	var typed, raw []string
	var input string
	cmd := &cobra.Command{
		Use:   "api <method> <path>",
		Short: "Make a request to neo's REST API",
		Long: `Make a request to neo's REST API and print the JSON answer.

The path is an API path such as /v1/info; the server is --host (or NEOMCPS_HOST). The paths, their parameters and
their bodies are described by neo's OpenAPI document at https://app.neomcps.com/openapi.json. JSON field names are
lowerCamelCase.

Parameters: -F/--field key=value converts true, false, null and integers to JSON values and reads @file (or @- for
standard input) as a string; -f/--raw-field key=value always sends a string. For GET, HEAD and DELETE the parameters
go in the query string; for other methods they form a JSON object body. With --input, the file is the body and the
parameters go in the query string. Nested objects and arrays need --input.

The answer is printed to standard output, also when neo refuses the call; the error, decoded from neo's error body,
goes to standard error and the exit status is 1 (4 when no credentials are set).`,
		Example: `  neomcps api GET /v1/orgs/acme
  neomcps api GET /v1/orgs/acme/workspaces -F pageSize=10
  neomcps api PATCH /v1/workspaces/<domain-id> -f name="Acme store"
  neomcps api POST /v1/builds --input build.json`,
		Args: exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			method, err := parseMethod(args[0])
			if err != nil {
				return usageError{cmd: cmd, err: err}
			}
			stdin := &onceReader{r: c.o.Stdin}
			fields, err := parseFields(typed, raw, func(name string) ([]byte, error) { return c.read(name, stdin) })
			if err != nil {
				return usageError{cmd: cmd, err: err}
			}
			req := api.Request{Method: method, Path: args[1]}
			switch {
			case input != "":
				body, err := c.read(input, stdin)
				if err != nil {
					return fmt.Errorf("--input: %w", err)
				}
				if !json.Valid(body) {
					return fmt.Errorf("--input %s is not JSON", input)
				}
				req.Body = body
				if req.Query, err = fields.query(); err != nil {
					return usageError{cmd: cmd, err: err}
				}
			case paramsInQuery(method):
				if req.Query, err = fields.query(); err != nil {
					return usageError{cmd: cmd, err: err}
				}
			case len(fields) > 0:
				if req.Body, err = fields.body(); err != nil {
					return usageError{cmd: cmd, err: err}
				}
			}
			client, _, err := c.client()
			if err != nil {
				return err
			}
			resp, err := client.Do(cmd.Context(), req)
			if resp != nil {
				if werr := writeBody(c.o.Stdout, resp.Body); werr != nil && err == nil {
					err = werr
				}
			}
			return err
		},
	}
	f := cmd.Flags()
	f.StringArrayVarP(&typed, "field", "F", nil, "add a typed parameter in `key=value` format")
	f.StringArrayVarP(&raw, "raw-field", "f", nil, "add a string parameter in `key=value` format")
	f.StringVar(&input, "input", "", "the request body, read from a `file` (\"-\" reads standard input)")
	return cmd
}

// read reads a file, or standard input for "-" (once per invocation).
func (c *cli) read(name string, stdin *onceReader) ([]byte, error) {
	if name == "-" {
		return stdin.ReadAll()
	}
	return c.o.ReadFile(name)
}

// onceReader hands out standard input once: --input - and @- cannot both read it.
type onceReader struct {
	r    io.Reader
	used bool
}

func (o *onceReader) ReadAll() ([]byte, error) {
	if o.used {
		return nil, errors.New("standard input can only be read once")
	}
	o.used = true
	return io.ReadAll(o.r)
}

// parseMethod upper-cases an HTTP method and checks that it is a token of letters.
func parseMethod(m string) (string, error) {
	m = strings.ToUpper(strings.TrimSpace(m))
	if m == "" || strings.IndexFunc(m, func(r rune) bool { return r < 'A' || r > 'Z' }) >= 0 {
		return "", fmt.Errorf("%q is not an HTTP method (GET, POST, PATCH, PUT, DELETE)", m)
	}
	return m, nil
}

// paramsInQuery reports whether a method's parameters go in the query string: neo's GET and DELETE routes take no
// body.
func paramsInQuery(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodDelete, http.MethodOptions:
		return true
	}
	return false
}

// field is one --field or --raw-field parameter; value is a string, bool, json.Number or nil (null).
type field struct {
	key   string
	value any
}

type fields []field

// parseFields reads the typed (-F) and raw (-f) parameters, in that order. readValue reads an @file value.
func parseFields(typed, raw []string, readValue func(string) ([]byte, error)) (fields, error) {
	var out fields
	for _, kv := range typed {
		k, v, err := splitField(kv)
		if err != nil {
			return nil, err
		}
		val, err := typedValue(v, readValue)
		if err != nil {
			return nil, fmt.Errorf("field %s: %w", k, err)
		}
		out = append(out, field{k, val})
	}
	for _, kv := range raw {
		k, v, err := splitField(kv)
		if err != nil {
			return nil, err
		}
		out = append(out, field{k, v})
	}
	return out, nil
}

func splitField(kv string) (string, string, error) {
	k, v, ok := strings.Cut(kv, "=")
	if !ok || strings.TrimSpace(k) == "" {
		return "", "", fmt.Errorf("field %q: use key=value", kv)
	}
	return k, v, nil
}

// typedValue converts a --field value the way gh api -F does.
func typedValue(v string, readValue func(string) ([]byte, error)) (any, error) {
	switch v {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null":
		return nil, nil
	}
	if strings.HasPrefix(v, "@") {
		b, err := readValue(v[1:])
		if err != nil {
			return nil, err
		}
		return string(b), nil
	}
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		return json.Number(v), nil
	}
	return v, nil
}

// query encodes the parameters as a query string; repeated keys repeat (a repeated field).
func (fs fields) query() (url.Values, error) {
	if len(fs) == 0 {
		return nil, nil
	}
	q := url.Values{}
	for _, f := range fs {
		switch v := f.value.(type) {
		case nil:
			return nil, fmt.Errorf("field %s: null cannot be sent in a query string", f.key)
		case bool:
			q.Add(f.key, strconv.FormatBool(v))
		case json.Number:
			q.Add(f.key, v.String())
		case string:
			q.Add(f.key, v)
		}
	}
	return q, nil
}

// body encodes the parameters as a JSON object.
func (fs fields) body() ([]byte, error) {
	obj := make(map[string]any, len(fs))
	for _, f := range fs {
		if _, dup := obj[f.key]; dup {
			return nil, fmt.Errorf("field %s is given twice: send arrays and nested objects with --input", f.key)
		}
		obj[f.key] = f.value
	}
	return json.Marshal(obj)
}

// writeBody prints an answer: JSON indented by two spaces, anything else as received.
func writeBody(w io.Writer, body []byte) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	if json.Valid(body) {
		var buf bytes.Buffer
		if err := json.Indent(&buf, bytes.TrimSpace(body), "", "  "); err == nil {
			buf.WriteByte('\n')
			_, err := w.Write(buf.Bytes())
			return err
		}
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	if !bytes.HasSuffix(body, []byte("\n")) {
		_, err := io.WriteString(w, "\n")
		return err
	}
	return nil
}
