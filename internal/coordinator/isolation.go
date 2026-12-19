package coordinator

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Isolation is resolved once per supervised launch, outside the agent checkout.
type Isolation struct {
	Image     string `yaml:"image"`
	CPUs      int    `yaml:"cpus"`
	MemoryMiB int    `yaml:"memory_mib"`
	Network   string `yaml:"network"`
	Access    string `yaml:"workspace"`
}

var imageName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9./_:@-]*$`)

func (i Isolation) validate() error {
	if !imageName.MatchString(i.Image) || i.CPUs < 1 || i.MemoryMiB < 16 {
		return errors.New("isolation.yaml: expected image, positive cpus and memory_mib >= 16")
	}
	if i.Network != "none" && i.Network != "bridge" {
		return errors.New("isolation.yaml: network must be none or bridge")
	}
	if i.Access != "ro" && i.Access != "rw" {
		return errors.New("isolation.yaml: workspace must be ro or rw")
	}
	return nil
}

// LoadIsolation leaves unlisted projects unchanged. Every runner in a listed
// project must match a policy, including retries with a different provider.
func LoadIsolation(dir, project, profile string) (*Isolation, error) {
	if dir == "" {
		return nil, errors.New("isolation: missing operator configuration directory")
	}
	b, ok, err := readSecureConfigFile(filepath.Join(dir, "isolation.yaml"))
	if err != nil || !ok {
		return nil, err
	}
	var config struct {
		Projects map[string]map[string]Isolation `yaml:"projects"`
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err := d.Decode(&config); err != nil {
		return nil, fmt.Errorf("isolation.yaml: %w", err)
	}
	if d.Decode(new(any)) != io.EOF || len(config.Projects) == 0 {
		return nil, errors.New("isolation.yaml: expected one document with projects")
	}
	profiles, found := config.Projects[project]
	if !found {
		return nil, nil
	}
	policy, found := profiles[profile]
	if !found {
		policy, found = profiles["*"]
	}
	if !found {
		return nil, fmt.Errorf("isolation.yaml: profile %q not allowed", profile)
	}
	if err := policy.validate(); err != nil {
		return nil, err
	}
	return &policy, nil
}

func (i Isolation) dockerArgs(root, binary, name string, args []string) ([]string, error) {
	if err := i.validate(); err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil || !filepath.IsAbs(root) || canonical != root || root == "/" || strings.ContainsAny(root, ",\"\r\n") {
		return nil, errors.New("isolation: invalid worktree mount")
	}
	if strings.TrimSpace(binary) == "" {
		return nil, errors.New("isolation: missing container executable")
	}
	mount := "type=bind,src=" + root + ",dst=/workspace,bind-recursive=disabled"
	if i.Access == "ro" {
		mount += ",readonly"
	}
	memory := strconv.Itoa(i.MemoryMiB) + "m"
	prefix := []string{"run", "--rm", "--pull=never", "--init", "--name", name, "-i", "--read-only",
		"--network", i.Network, "--cpus", strconv.Itoa(i.CPUs), "--memory", memory, "--memory-swap", memory,
		"--pids-limit", "256", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--tmpfs", "/tmp:rw,nosuid,nodev,size=64m",
		"--env", "HOME=/tmp", "--workdir", "/workspace", "--mount", mount, "--entrypoint", binary, i.Image}
	return append(prefix, args...), nil
}

// Keep Docker CLI credentials on the host. No --env from the provider or
// inherited runner environment is forwarded to the container.
func dockerClientEnv() []string {
	var env []string
	for _, key := range []string{"PATH", "HOME", "TMPDIR", "DOCKER_CONFIG", "DOCKER_CONTEXT"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func isolatedCommand(opts StartProcessOptions, args []string) ([]string, func(), error) {
	name := fmt.Sprintf("vrn-%x", rand.Text())
	argv, err := opts.Isolation.dockerArgs(opts.WorkDir, opts.Profile.Binary, name, args)
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, opts.Binary, "rm", "-f", name)
		cmd.Env = dockerClientEnv()
		_ = cmd.Run() // --rm normally removes it before the client exits.
	}
	return argv, cleanup, nil
}
