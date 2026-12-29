package coordinator

import (
	"bytes"
	"errors"
	"go.yaml.in/yaml/v3"
	"io"
	"path/filepath"
	"strings"
)

// WorkspaceSettings is operator-owned. Never read a command from a checkout.
type WorkspaceSettings struct {
	Preview []string `yaml:"preview"`
	Editor  []string `yaml:"editor"`
}

func LoadWorkspaceSettings(dir, project string) (WorkspaceSettings, error) {
	var zero WorkspaceSettings
	if !filepath.IsAbs(dir) {
		return zero, errors.New("workspace: missing config directory")
	}
	data, exists, err := readSecureConfigFile(filepath.Join(dir, "workspace.yaml"))
	if err != nil || !exists {
		return zero, err
	}
	var config struct {
		Projects map[string]WorkspaceSettings `yaml:"projects"`
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(&config); err != nil {
		return zero, err
	}
	if d.Decode(new(any)) != io.EOF {
		return zero, errors.New("workspace.yaml: expected one document")
	}
	cfg := config.Projects[project]
	for _, cmd := range [][]string{cfg.Preview, cfg.Editor} {
		if len(cmd) > 0 && (!filepath.IsAbs(cmd[0]) || strings.ContainsRune(cmd[0], 0)) {
			return zero, errors.New("workspace.yaml: absolute executable path required")
		}
	}
	return cfg, nil
}
