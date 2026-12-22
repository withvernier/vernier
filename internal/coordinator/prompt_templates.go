package coordinator

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"text/template"
)

//go:embed prompts/*.tmpl.md
var embeddedPromptTemplates embed.FS

const (
	PromptTemplateChiefMain          = "chief_main.tmpl.md"
	PromptTemplateChiefIntake        = "chief_intake.tmpl.md"
	PromptTemplateChiefJournalDigest = "chief_journal_digest.tmpl.md"
	PromptTemplateIntakeMap          = "intake_map.tmpl.md"
	PromptTemplateIntakeReduce       = "intake_reduce.tmpl.md"
	PromptTemplateDispatch           = "dispatch.tmpl.md"
	PromptTemplateResume             = "resume.tmpl.md"

	// MaxPromptTemplateBytes caps operator prompt override files at 64 KiB.
	MaxPromptTemplateBytes = 64 * 1024
)

// ResolveUserPromptsDir returns the operator prompt override directory.
// Uses VRN_PROMPTS_DIR when set; otherwise defaults to ~/.vernier/prompts.
func ResolveUserPromptsDir() string {
	if dir := strings.TrimSpace(os.Getenv("VRN_PROMPTS_DIR")); dir != "" {
		return filepath.Clean(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".vernier", "prompts")
}

func validatePromptTemplateName(name string) error {
	if name == "" || name == ".tmpl.md" ||
		strings.Contains(name, "/") ||
		strings.Contains(name, "\\") ||
		strings.Contains(name, "..") ||
		strings.ContainsRune(name, '\x00') ||
		filepath.Base(name) != name ||
		!strings.HasSuffix(name, ".tmpl.md") {
		return fmt.Errorf("invalid prompt template name %q", name)
	}
	return nil
}

func readUserPromptOverride(name string) (string, bool, error) {
	dir := ResolveUserPromptsDir()
	if dir == "" {
		return "", false, nil
	}
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", true, fmt.Errorf("stat prompts dir: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return "", true, errors.New("prompts directory must not be a symlink")
	}
	if !dirInfo.IsDir() {
		return "", true, errors.New("prompts path is not a directory")
	}

	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", true, fmt.Errorf("lstat override: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", true, errors.New("symlink override is not allowed")
	}
	if !info.Mode().IsRegular() {
		return "", true, fmt.Errorf("override is not a regular file (mode %s)", info.Mode())
	}
	if info.Size() > MaxPromptTemplateBytes {
		return "", true, fmt.Errorf("override size %d exceeds %d byte limit", info.Size(), MaxPromptTemplateBytes)
	}

	f, err := os.Open(path)
	if err != nil {
		return "", true, fmt.Errorf("open override: %w", err)
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return "", true, fmt.Errorf("stat open override: %w", err)
	}
	if !os.SameFile(info, fi) || !fi.Mode().IsRegular() {
		return "", true, errors.New("override changed during open or is not a regular file")
	}
	if fi.Size() > MaxPromptTemplateBytes {
		return "", true, fmt.Errorf("override size %d exceeds %d byte limit", fi.Size(), MaxPromptTemplateBytes)
	}

	raw, err := io.ReadAll(io.LimitReader(f, MaxPromptTemplateBytes+1))
	if err != nil {
		return "", true, fmt.Errorf("read override: %w", err)
	}
	if len(raw) > MaxPromptTemplateBytes {
		return "", true, fmt.Errorf("override exceeds %d byte limit", MaxPromptTemplateBytes)
	}
	return string(raw), true, nil
}

func renderPromptTemplateSource(name, src string, data any) (string, error) {
	tmpl, err := template.New(name).Option("missingkey=error").Parse(src)
	if err != nil {
		return "", fmt.Errorf("parse template: %w", err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("render template: %w", err)
	}
	return buf.String(), nil
}

// RenderPromptTemplate renders a coordinator prompt template with fail-safe operator override support.
// Invalid or failing overrides in ~/.vernier/prompts/<name> are logged and fall back to the embedded template.
func RenderPromptTemplate(name string, data any) (string, error) {
	if err := validatePromptTemplateName(name); err != nil {
		return "", err
	}
	if src, present, err := readUserPromptOverride(name); present {
		if err != nil {
			log.Printf("vernier: coordinator prompt override %s rejected (%v); falling back to embedded template", name, err)
		} else if rendered, renderErr := renderPromptTemplateSource(name, src, data); renderErr != nil {
			log.Printf("vernier: coordinator prompt override %s rejected (%v); falling back to embedded template", name, renderErr)
		} else {
			return rendered, nil
		}
	}
	raw, err := embeddedPromptTemplates.ReadFile("prompts/" + name)
	if err != nil {
		return "", fmt.Errorf("load embedded prompt template %q: %w", name, err)
	}
	return renderPromptTemplateSource(name, string(raw), data)
}

func renderEmbeddedOrUserPrompt(name string, data any) string {
	out, err := RenderPromptTemplate(name, data)
	if err != nil {
		panic(fmt.Sprintf("coordinator: failed to render prompt template %q: %v", name, err))
	}
	return out
}
