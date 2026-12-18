package agentcli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vernier/internal/openspec"
)

func archBootstrapCommand(args []string) (object, error) {
	f := flags("arch bootstrap")
	dir := f.String("dir", ".", "")
	write := f.Bool("write", false, "")
	force := f.Bool("force", false, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, fmt.Errorf("%s", usage)
	}

	targetDir := strings.TrimSpace(*dir)
	if targetDir == "" {
		targetDir = "."
	}
	res, err := openspec.BootstrapArchitecture(targetDir, openspec.BootstrapOptions{})
	if err != nil {
		return nil, err
	}

	out := object{
		"dir":               targetDir,
		"written":           false,
		"files":             []string{},
		"stack":             res.Stack,
		"components":        res.Components,
		"debt":              res.Debt,
		"architecture_yaml": res.ArchitectureYAML,
		"policy_yaml":       res.PolicyYAML,
	}
	if !*write {
		return out, nil
	}

	targets := []struct {
		rel  string
		body string
	}{
		{rel: "openspec/architecture.yaml", body: res.ArchitectureYAML},
		{rel: ".vernier/policy.yaml", body: res.PolicyYAML},
	}
	if !*force {
		var existing []string
		for _, t := range targets {
			full := filepath.Join(targetDir, filepath.FromSlash(t.rel))
			if _, statErr := os.Lstat(full); statErr == nil {
				existing = append(existing, t.rel)
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return nil, statErr
			}
		}
		if len(existing) > 0 {
			return nil, fmt.Errorf("arch bootstrap: refusing to overwrite existing files without --force: %s", strings.Join(existing, ", "))
		}
	}

	writtenFiles := make([]string, 0, len(targets))
	for _, t := range targets {
		full := filepath.Join(targetDir, filepath.FromSlash(t.rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(full, []byte(t.body), 0o644); err != nil {
			return nil, err
		}
		writtenFiles = append(writtenFiles, t.rel)
	}
	out["written"] = true
	out["files"] = writtenFiles
	return out, nil
}
