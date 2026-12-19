package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRuntimeConfigPrint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("VRN_BACKUP_KEEP", "9")
	t.Setenv("VRN_JIRA_TOKEN", "private-marker")
	var buf bytes.Buffer
	if err := printRuntimeConfig(&buf, nil); err != nil {
		t.Fatal(err)
	}
	raw := buf.String()
	if strings.Contains(raw, "private-marker") || !strings.Contains(raw, "keep: 9") || !strings.Contains(raw, "VRN_BACKUP_KEEP") {
		t.Fatal(raw)
	}
}
