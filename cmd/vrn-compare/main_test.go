package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestCompare(t *testing.T) {
	var buf bytes.Buffer
	if err := run(t.Context(), []string{"../../examples/changed.json"}, nil, &buf); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"Принято 1 из 2", "версия устарела", "v1 -> v2", "не подтверждена"} {
		if !strings.Contains(buf.String(), part) {
			t.Fatal(buf.String())
		}
	}
	buf.Reset()
	file, err := os.Open("../../examples/pending.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := run(t.Context(), []string{"-json", "-"}, file, &buf); err != nil || !json.Valid(buf.Bytes()) {
		t.Fatal(err, buf.String())
	}
}

func TestRefuseMixedInput(t *testing.T) {
	if err := run(t.Context(), []string{"-hub", "https://example.invalid", "-task", "id", "-"}, nil, &bytes.Buffer{}); err == nil {
		t.Fatal("ambiguous input")
	}
}
