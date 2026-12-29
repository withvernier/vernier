package reviewpolicy

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

const (
	DefaultDiskCleanupCommandTimeout = 2 * time.Minute
	MinDiskCleanupCommandTimeout     = time.Second
	MaxDiskCleanupCommandTimeout     = 30 * time.Minute
)

// DiskCleanupConfig defines declarative disk cleanup rules in .vernier/policy.yaml.
type DiskCleanupConfig struct {
	Enabled          bool
	AutoDetect       bool
	DisableProviders []string
	Paths            []string
	Commands         []DiskCleanupCommand
}

// DiskCleanupCommand defines a validated custom cleanup command in .vernier/policy.yaml.
type DiskCleanupCommand struct {
	Name    string
	Command string
	Timeout time.Duration
}

type rawDiskCleanupConfig struct {
	Enabled          *bool                   `yaml:"enabled"`
	AutoDetect       *bool                   `yaml:"auto_detect"`
	DisableProviders []string                `yaml:"disable_providers"`
	Paths            []string                `yaml:"paths"`
	Commands         []rawDiskCleanupCommand `yaml:"commands"`
}

type rawDiskCleanupCommand struct {
	Name    string         `yaml:"name"`
	Command string         `yaml:"command"`
	Timeout *time.Duration `yaml:"timeout"`
}

// DefaultDiskCleanupConfig returns the default declarative disk cleanup policy.
func DefaultDiskCleanupConfig() DiskCleanupConfig {
	return DiskCleanupConfig{
		Enabled:    true,
		AutoDetect: true,
	}
}

func parseDiskCleanupConfig(raw *rawDiskCleanupConfig) (DiskCleanupConfig, error) {
	cfg := DefaultDiskCleanupConfig()
	if raw == nil {
		return cfg, nil
	}
	if raw.Enabled != nil {
		cfg.Enabled = *raw.Enabled
	}
	if raw.AutoDetect != nil {
		cfg.AutoDetect = *raw.AutoDetect
	}
	providers, err := parseDiskCleanupProviders(raw.DisableProviders)
	if err != nil {
		return DiskCleanupConfig{}, err
	}
	cfg.DisableProviders = providers

	paths, err := parseDiskCleanupPaths(raw.Paths)
	if err != nil {
		return DiskCleanupConfig{}, err
	}
	cfg.Paths = paths

	cmds, err := parseDiskCleanupCommands(raw.Commands)
	if err != nil {
		return DiskCleanupConfig{}, err
	}
	cfg.Commands = cmds
	return cfg, nil
}

func parseDiskCleanupProviders(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	for i, item := range raw {
		norm := strings.ToLower(strings.TrimSpace(item))
		if !isSafeCleanupIdentifier(norm) {
			return nil, fmt.Errorf("disk_cleanup.disable_providers[%d]: недопустимое имя провайдера %q", i, item)
		}
		if !slices.Contains(out, norm) {
			out = append(out, norm)
		}
	}
	return out, nil
}

func parseDiskCleanupPaths(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	for i, item := range raw {
		norm, err := ValidateDiskCleanupPath(item)
		if err != nil {
			return nil, fmt.Errorf("disk_cleanup.paths[%d]: %w", i, err)
		}
		if !slices.Contains(out, norm) {
			out = append(out, norm)
		}
	}
	return out, nil
}

func parseDiskCleanupCommands(raw []rawDiskCleanupCommand) ([]DiskCleanupCommand, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]DiskCleanupCommand, 0, len(raw))
	for i, item := range raw {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = fmt.Sprintf("cleanup-%d", i+1)
		}
		cmd, err := ValidateDiskCleanupCommand(item.Command)
		if err != nil {
			return nil, fmt.Errorf("disk_cleanup.commands[%d] (%s): %w", i, name, err)
		}
		timeout := DefaultDiskCleanupCommandTimeout
		if item.Timeout != nil {
			if *item.Timeout < MinDiskCleanupCommandTimeout || *item.Timeout > MaxDiskCleanupCommandTimeout {
				return nil, fmt.Errorf("disk_cleanup.commands[%d] (%s): timeout должен быть от %s до %s", i, name, MinDiskCleanupCommandTimeout, MaxDiskCleanupCommandTimeout)
			}
			timeout = *item.Timeout
		}
		out = append(out, DiskCleanupCommand{
			Name:    name,
			Command: cmd,
			Timeout: timeout,
		})
	}
	return out, nil
}

// Validate validates all fields of DiskCleanupConfig.
func (c DiskCleanupConfig) Validate() error {
	for i, p := range c.DisableProviders {
		if !isSafeCleanupIdentifier(strings.ToLower(strings.TrimSpace(p))) {
			return fmt.Errorf("disk_cleanup.disable_providers[%d]: недопустимое имя провайдера %q", i, p)
		}
	}
	for i, p := range c.Paths {
		if _, err := ValidateDiskCleanupPath(p); err != nil {
			return fmt.Errorf("disk_cleanup.paths[%d]: %w", i, err)
		}
	}
	for i, cmd := range c.Commands {
		if _, err := ValidateDiskCleanupCommand(cmd.Command); err != nil {
			return fmt.Errorf("disk_cleanup.commands[%d]: %w", i, err)
		}
		if cmd.Timeout != 0 && (cmd.Timeout < MinDiskCleanupCommandTimeout || cmd.Timeout > MaxDiskCleanupCommandTimeout) {
			return fmt.Errorf("disk_cleanup.commands[%d]: timeout должен быть от %s до %s", i, MinDiskCleanupCommandTimeout, MaxDiskCleanupCommandTimeout)
		}
	}
	return nil
}

// ValidateDiskCleanupPath normalizes and validates a relative path declared in disk_cleanup.paths.
// Rejects empty paths, absolute paths, home/env expansions, globs, traversal, and protected repo directories.
func ValidateDiskCleanupPath(raw string) (string, error) {
	if strings.ContainsAny(raw, "\x00\r\n\t") {
		return "", fmt.Errorf("управляющие символы запрещены в пути %q", raw)
	}
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if s == "" {
		return "", errors.New("пустой путь запрещён в disk_cleanup")
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || hasWindowsDrivePrefix(s) {
		return "", fmt.Errorf("абсолютный или домашний путь %q запрещён в disk_cleanup", raw)
	}
	if strings.ContainsAny(s, "*?[]{}$%") {
		return "", fmt.Errorf("шаблоны и переменные окружения запрещены в пути %q", raw)
	}
	for seg := range strings.SplitSeq(s, "/") {
		if seg == ".." {
			return "", fmt.Errorf("переход '..' запрещён в disk_cleanup: %q", raw)
		}
		if isProtectedCleanupSegment(seg) {
			return "", fmt.Errorf("путь %q затрагивает защищённый каталог и запрещён в disk_cleanup", raw)
		}
	}
	cleaned := path.Clean(strings.TrimSuffix(s, "/"))
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("недопустимый путь %q в disk_cleanup", raw)
	}
	firstSeg, _, _ := strings.Cut(cleaned, "/")
	if isProtectedCleanupSegment(firstSeg) {
		return "", fmt.Errorf("путь %q затрагивает защищённый каталог и запрещён в disk_cleanup", raw)
	}
	return cleaned, nil
}

var blockedCleanupBinaries = map[string]struct{}{
	"sh": {}, "bash": {}, "zsh": {}, "dash": {}, "fish": {}, "cmd": {}, "powershell": {}, "pwsh": {},
	"eval": {}, "exec": {}, "env": {},
	"sudo": {}, "su": {}, "doas": {}, "pkexec": {},
	"rm": {}, "rmdir": {}, "unlink": {}, "shred": {},
	"mkfs": {}, "dd": {}, "fdisk": {}, "diskutil": {}, "format": {},
	"chmod": {}, "chown": {}, "mount": {}, "umount": {},
	"kill": {}, "pkill": {}, "killall": {}, "reboot": {}, "shutdown": {}, "halt": {},
	"curl": {}, "wget": {}, "nc": {}, "ncat": {}, "ssh": {}, "scp": {}, "rsync": {},
}

// ValidateDiskCleanupCommand validates a declarative cleanup command against shell injection,
// privilege escalation, destructive system binaries, and path traversal.
func ValidateDiskCleanupCommand(raw string) (string, error) {
	if strings.ContainsAny(raw, "\x00\r\n`") {
		return "", errors.New("некорректная команда очистки: запрещённые управляющие символы")
	}
	cmd := strings.TrimSpace(raw)
	if cmd == "" {
		return "", errors.New("пустая команда очистки запрещена")
	}
	if strings.ContainsAny(cmd, ";|&<>") || strings.Contains(cmd, "$(") || strings.Contains(cmd, ":(){") {
		return "", errors.New("небезопасная команда очистки: запрещены метасимволы оболочки")
	}
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return "", errors.New("пустая команда очистки запрещена")
	}
	bin := fields[0]
	if strings.ContainsAny(bin, "/\\") {
		return "", fmt.Errorf("небезопасная команда очистки: исполняемый файл %q не должен содержать путь", bin)
	}
	lowerBin := strings.ToLower(bin)
	if _, blocked := blockedCleanupBinaries[lowerBin]; blocked {
		return "", fmt.Errorf("небезопасная команда очистки: запрещённый исполняемый файл %q", bin)
	}
	for _, arg := range fields[1:] {
		if err := validateCleanupCommandArg(arg); err != nil {
			return "", err
		}
	}
	return cmd, nil
}

func validateCleanupCommandArg(arg string) error {
	norm := strings.ReplaceAll(arg, "\\", "/")
	if norm == "/" || strings.HasPrefix(norm, "~/") || norm == "~" {
		return fmt.Errorf("небезопасный аргумент команды очистки %q", arg)
	}
	for seg := range strings.SplitSeq(norm, "/") {
		if seg == ".." {
			return fmt.Errorf("переход '..' запрещён в аргументе команды очистки %q", arg)
		}
	}
	return nil
}

func isProtectedCleanupSegment(seg string) bool {
	trimmed := strings.ToLower(strings.TrimRight(seg, " ."))
	return trimmed == ".git" || trimmed == ".vernier" || trimmed == ".worktrees"
}

func hasWindowsDrivePrefix(s string) bool {
	if len(s) < 2 || s[1] != ':' {
		return false
	}
	c := s[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isSafeCleanupIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}
