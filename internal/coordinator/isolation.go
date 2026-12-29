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

	"go.yaml.in/yaml/v3"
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
	gitMounts, err := resolveWorktreeGitMounts(root)
	if err != nil {
		return nil, err
	}
	mount := formatBindMount(root, "/workspace", i.Access == "ro")
	memory := strconv.Itoa(i.MemoryMiB) + "m"
	prefix := []string{"run", "--rm", "--pull=never", "--init", "--name", name, "-i", "--read-only",
		"--network", i.Network, "--cpus", strconv.Itoa(i.CPUs), "--memory", memory, "--memory-swap", memory,
		"--pids-limit", "256", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--tmpfs", "/tmp:rw,nosuid,nodev,size=64m",
		"--env", "HOME=/tmp", "--workdir", "/workspace", "--mount", mount}
	for _, gm := range gitMounts {
		prefix = append(prefix, "--mount", formatBindMount(gm, gm, i.Access == "ro"))
	}
	prefix = append(prefix, "--entrypoint", binary, i.Image)
	return append(prefix, args...), nil
}

func formatBindMount(src, dst string, readonly bool) string {
	mount := "type=bind,src=" + src + ",dst=" + dst + ",bind-recursive=disabled"
	if readonly {
		mount += ",readonly"
	}
	return mount
}

// resolveWorktreeGitMounts detects a linked Git worktree (.git regular file with "gitdir: ...")
// and returns the canonical git-common-dir (plus gitdir if outside common-dir) to bind-mount
// at the same absolute path so git commands inside the container can access objects and refs.
func resolveWorktreeGitMounts(root string) ([]string, error) {
	dotGit := filepath.Join(root, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("isolation: inspect .git: %w", err)
	}
	if info.IsDir() {
		return nil, nil
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("isolation: unsupported .git entry in worktree")
	}
	gitDirRaw, err := readGitPointerFile(dotGit, "gitdir:")
	if err != nil {
		return nil, err
	}
	gitDir, err := resolveSafeGitDir(root, gitDirRaw)
	if err != nil {
		return nil, err
	}
	commonDir := gitDir
	commonFile := filepath.Join(gitDir, "commondir")
	if cInfo, err := os.Lstat(commonFile); err == nil && cInfo.Mode().IsRegular() {
		relCommon, err := readBoundedSingleLine(commonFile)
		if err != nil {
			return nil, fmt.Errorf("isolation: read commondir: %w", err)
		}
		commonDir, err = resolveSafeGitDir(gitDir, relCommon)
		if err != nil {
			return nil, err
		}
	}
	if !looksLikeGitCommonDir(commonDir) {
		return nil, errors.New("isolation: worktree git-common-dir is not a valid git repository directory")
	}
	mounts := []string{commonDir}
	if !pathWithin(commonDir, gitDir) {
		mounts = append(mounts, gitDir)
	}
	return mounts, nil
}

func readGitPointerFile(path, prefix string) (string, error) {
	line, err := readBoundedSingleLine(path)
	if err != nil {
		return "", fmt.Errorf("isolation: read %s: %w", filepath.Base(path), err)
	}
	rest, ok := strings.CutPrefix(line, prefix)
	if !ok {
		return "", fmt.Errorf("isolation: invalid %s format", filepath.Base(path))
	}
	target := strings.TrimSpace(rest)
	if target == "" {
		return "", fmt.Errorf("isolation: empty %s target", filepath.Base(path))
	}
	return target, nil
}

func readBoundedSingleLine(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(string(raw), "\n")
	return strings.TrimSpace(line), nil
}

func resolveSafeGitDir(baseDir, rawTarget string) (string, error) {
	target := strings.TrimSpace(rawTarget)
	if target == "" {
		return "", errors.New("isolation: empty gitdir path")
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(baseDir, target)
	}
	canonical, err := filepath.EvalSymlinks(filepath.Clean(target))
	if err != nil {
		return "", fmt.Errorf("isolation: resolve gitdir: %w", err)
	}
	if !filepath.IsAbs(canonical) || canonical == "/" || strings.ContainsAny(canonical, ",\"\r\n") {
		return "", errors.New("isolation: invalid resolved gitdir mount")
	}
	fi, err := os.Stat(canonical)
	if err != nil || !fi.IsDir() {
		return "", errors.New("isolation: resolved gitdir is not a directory")
	}
	return canonical, nil
}

func looksLikeGitCommonDir(dir string) bool {
	headInfo, headErr := os.Stat(filepath.Join(dir, "HEAD"))
	objInfo, objErr := os.Stat(filepath.Join(dir, "objects"))
	return headErr == nil && !headInfo.IsDir() && objErr == nil && objInfo.IsDir()
}

func pathWithin(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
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
