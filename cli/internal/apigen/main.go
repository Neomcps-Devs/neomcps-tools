// Command apigen generates internal/api/neo.gen.go, the typed client of neo's REST API, from spec/openapi.json: a
// type per definition and a Client method per operation. It uses only the standard library and refuses any part of
// the spec it does not handle. Run it with `go generate ./internal/api`.
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	spec := flag.String("spec", "", "the OpenAPI document (spec/openapi.json)")
	out := flag.String("out", "", "the Go file to write")
	flag.Parse()
	if *spec == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: apigen -spec <openapi.json> -out <file.go>")
		os.Exit(2)
	}
	if err := run(*spec, *out); err != nil {
		fmt.Fprintln(os.Stderr, "apigen:", err)
		os.Exit(1)
	}
}

func run(spec, out string) error {
	b, err := os.ReadFile(spec)
	if err != nil {
		return err
	}
	src, err := generate(b)
	if err != nil {
		return fmt.Errorf("%s: %w", spec, err)
	}
	return os.WriteFile(out, src, 0o644)
}
