package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestVrnAgentRespectsVRNLangAndFlag(t *testing.T) {
	t.Setenv("VRN_LANG", "en")

	var out bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn-agent", []string{"--help"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("vrn-agent --help failed: %v", err)
	}
	if !strings.Contains(out.String(), "Unprivileged AI agent CLI") {
		t.Fatalf("expected English vrn-agent help, got:\n%s", out.String())
	}

	err := runWithProgram(t.Context(), "vrn-agent", []string{"close", "VRN-1"}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "available only to the operator") {
		t.Fatalf("expected English operator-only error, got %v", err)
	}

	err = runWithProgram(t.Context(), "vrn-agent", []string{"--lang", "es", "close", "VRN-1"}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "solo está disponible para el operador") {
		t.Fatalf("expected Spanish operator-only error, got %v", err)
	}
}
