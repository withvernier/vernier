//go:build ignore

package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"vernier/internal/desk"
)

func main() {
	out := flag.String("out", "", "Output path for OpenAPI 3.1 JSON (stdout if empty)")
	flag.Parse()

	raw, err := desk.OpenAPISpecJSON()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, raw, "", "  "); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	pretty.WriteByte('\n')

	if *out == "" {
		_, _ = os.Stdout.Write(pretty.Bytes())
		return
	}
	if err := os.WriteFile(*out, pretty.Bytes(), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
