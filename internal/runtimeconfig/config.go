// Package runtimeconfig loads non-secret, operator-owned Vernier settings.
package runtimeconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	BackupInterval = 6 * time.Hour
	BackupKeep     = 5
	BackupTimeout  = 2 * time.Minute
	MigrationIdle  = 15 * time.Minute
)

type Backup struct {
	Directory string        `yaml:"directory,omitempty"`
	Interval  time.Duration `yaml:"interval"`
	Keep      int           `yaml:"keep"`
	Timeout   time.Duration `yaml:"timeout"`
}

type Startup struct {
	MigrationIdleTimeout time.Duration `yaml:"migration_idle_timeout"`
}

type PRHost struct {
	Provider string `yaml:"provider"`
	APIBase  string `yaml:"api_base,omitempty"`
}

type Integrations struct {
	JiraTimeout         time.Duration     `yaml:"jira_timeout"`
	JiraRetryBudget     time.Duration     `yaml:"jira_retry_budget"`
	GitRemoteTimeout    time.Duration     `yaml:"git_remote_timeout"`
	PRTimeout           time.Duration     `yaml:"pr_timeout"`
	LlamaStartupTimeout time.Duration     `yaml:"llama_startup_timeout"`
	EmbedTimeout        time.Duration     `yaml:"embed_timeout"`
	EmbedHTTPTimeout    time.Duration     `yaml:"embed_http_timeout"`
	PDFTimeout          time.Duration     `yaml:"pdf_timeout"`
	MaxFileBytes        int               `yaml:"max_file_bytes"`
	TreeMaxBytes        int               `yaml:"tree_max_bytes"`
	TreeMaxFiles        int               `yaml:"tree_max_files"`
	PRHosts             map[string]PRHost `yaml:"pr_hosts,omitempty"`
}

type Config struct {
	Backup       Backup            `yaml:"backup"`
	Startup      Startup           `yaml:"startup"`
	Integrations Integrations      `yaml:"integrations"`
	Server       Server            `yaml:"server,omitempty"`
	Auth         Auth              `yaml:"auth,omitempty"`
	Sources      map[string]string `yaml:"-"`
}

func Defaults() Config {
	return Config{
		Backup:  Backup{Interval: BackupInterval, Keep: BackupKeep, Timeout: BackupTimeout},
		Startup: Startup{MigrationIdleTimeout: MigrationIdle},
		Integrations: Integrations{
			JiraTimeout: 5 * time.Second, JiraRetryBudget: 8 * time.Second, GitRemoteTimeout: time.Minute, PRTimeout: 10 * time.Second,
			LlamaStartupTimeout: 30 * time.Second, EmbedTimeout: time.Minute, EmbedHTTPTimeout: 8 * time.Second, PDFTimeout: 15 * time.Second,
			MaxFileBytes: 10 << 20, TreeMaxBytes: 64 << 20, TreeMaxFiles: 16384,
		},
		Sources: make(map[string]string),
	}
}

func readPrivate(path string, required bool) ([]byte, error) {
	before, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if required {
			return nil, err
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || !dir.IsDir() || !privateOwner(dir, before) {
		return nil, errors.New("нужен личный файл 0600 владельца в защищённом каталоге без ссылок")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(before, current) || !privateOwner(dir, current) {
		return nil, errors.New("файл изменился при открытии")
	}
	const limit = 256 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > limit {
		return nil, errors.New("размер превышает 256 КиБ")
	}
	return data, err
}

func Load() (Config, error) { return LoadForProject("") }

// LoadForProject accepts only backup overrides for a project. No repository
// file can select service endpoints or influence another project's retention.
func LoadForProject(project string) (Config, error) {
	path, explicit, err := resolveConfigPath()
	if err != nil {
		return Config{}, err
	}
	var data []byte
	if path != "" {
		if IsContainerMode() {
			data, err = readContainerConfig(path, explicit)
		} else {
			data, err = readPrivate(path, explicit)
		}
		if err != nil {
			return Config{}, fmt.Errorf("%s: %w", path, err)
		}
	}
	cfg, err := parse(data, project)
	if err != nil {
		if path == "" {
			return Config{}, err
		}
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

type document struct {
	Config   `yaml:",inline"`
	Projects map[string]struct {
		Backup yaml.Node `yaml:"backup"`
	} `yaml:"projects"`
}

func parse(data []byte, project string) (Config, error) {
	doc := document{Config: Defaults()}
	var node yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&node); err != io.EOF {
		if err != nil || len(node.Content) != 1 || node.Content[0].Kind != yaml.MappingNode || dec.Decode(new(yaml.Node)) != io.EOF {
			return Config{}, errors.New("ожидается один документ YAML с именованными полями")
		}
		if err := recordSources(node.Content[0], "", doc.Sources, 0); err != nil {
			return Config{}, err
		}
		if err := strict(data, &doc); err != nil {
			return Config{}, err
		}
	}
	if err := validate(doc.Config); err != nil {
		return Config{}, err
	}
	base := doc.Backup
	for id, override := range doc.Projects {
		if strings.TrimSpace(id) == "" || override.Backup.Kind != yaml.MappingNode {
			return Config{}, errors.New("projects: укажите идентификатор проекта и backup")
		}
		merged := base
		raw, err := yaml.Marshal(&override.Backup)
		if err != nil {
			return Config{}, err
		}
		if err = strict(raw, &merged); err != nil {
			return Config{}, fmt.Errorf("projects.%s.backup: %w", id, err)
		}
		if err = checkBackup(merged); err != nil {
			return Config{}, fmt.Errorf("projects.%s: %w", id, err)
		}
		if id == project {
			doc.Backup = merged
			for i := 0; i < len(override.Backup.Content); i += 2 {
				doc.Sources["backup."+override.Backup.Content[i].Value] = "projects." + id
			}
		}
	}
	if err := envOverrides(&doc.Config); err != nil {
		return Config{}, err
	}
	return doc.Config, validate(doc.Config)
}

func strict(raw []byte, dst any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("ошибка параметров: %w", err)
	}
	return nil
}

func recordSources(node *yaml.Node, path string, src map[string]string, depth int) error {
	if node.Kind == yaml.SequenceNode {
		if depth > 5 {
			return fmt.Errorf("строка %d: недопустимое поле", node.Line)
		}
		for _, item := range node.Content {
			if item.Kind != yaml.ScalarNode || item.Tag == "!!null" {
				return fmt.Errorf("%s: ожидается значение", path)
			}
		}
		if !strings.HasPrefix(path, "projects.") {
			src[path] = "runtime.yaml"
		}
		return nil
	}
	if node.Kind != yaml.MappingNode {
		if node.Kind != yaml.ScalarNode || node.Tag == "!!null" {
			return fmt.Errorf("%s: ожидается значение", path)
		}
		if !strings.HasPrefix(path, "projects.") {
			src[path] = "runtime.yaml"
		}
		return nil
	}
	for i := 0; i < len(node.Content); i += 2 {
		k := node.Content[i]
		if k.Tag != "!!str" || k.Kind != yaml.ScalarNode || depth > 5 {
			return fmt.Errorf("строка %d: недопустимое поле", k.Line)
		}
		name := k.Value
		if path != "" {
			name = path + "." + name
		}
		if err := recordSources(node.Content[i+1], name, src, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func envOverrides(c *Config) error {
	for _, v := range []struct {
		name, key string
		target    *time.Duration
	}{
		{"VRN_BACKUP_INTERVAL", "backup.interval", &c.Backup.Interval},
		{"VRN_BACKUP_TIMEOUT", "backup.timeout", &c.Backup.Timeout},
		{"VRN_MIGRATION_IDLE_TIMEOUT", "startup.migration_idle_timeout", &c.Startup.MigrationIdleTimeout},
	} {
		if raw, ok := os.LookupEnv(v.name); ok {
			d, err := time.ParseDuration(raw)
			if err != nil {
				return fmt.Errorf("%s: ожидается длительность с единицей времени", v.name)
			}
			*v.target = d
			c.Sources[v.key] = v.name
		}
	}
	if raw, ok := os.LookupEnv("VRN_BACKUP_KEEP"); ok {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return errors.New("VRN_BACKUP_KEEP: ожидается целое число")
		}
		c.Backup.Keep = n
		c.Sources["backup.keep"] = "VRN_BACKUP_KEEP"
	}
	return envServerOverrides(c)
}

func checkBackup(b Backup) error {
	if b.Directory != "" && (!filepath.IsAbs(b.Directory) || filepath.Clean(b.Directory) != b.Directory || b.Directory == string(os.PathSeparator)) {
		return errors.New("backup.directory: укажите абсолютный путь к отдельному каталогу")
	}
	if b.Interval < time.Minute || b.Interval > 365*24*time.Hour {
		return errors.New("backup.interval: от 1m до 8760h")
	}
	if b.Keep < 1 || b.Keep > 10000 {
		return errors.New("backup.keep: от 1 до 10000")
	}
	if b.Timeout < time.Second || b.Timeout > 24*time.Hour {
		return errors.New("backup.timeout: от 1s до 24h")
	}
	return nil
}

func validate(c Config) error {
	if err := checkBackup(c.Backup); err != nil {
		return err
	}
	if d := c.Startup.MigrationIdleTimeout; d < time.Second || d > 24*time.Hour || d%time.Millisecond != 0 {
		return errors.New("startup.migration_idle_timeout: от 1s до 24h с точностью до миллисекунд")
	}
	i := c.Integrations
	for key, d := range map[string]time.Duration{
		"jira_timeout": i.JiraTimeout, "jira_retry_budget": i.JiraRetryBudget, "git_remote_timeout": i.GitRemoteTimeout,
		"pr_timeout": i.PRTimeout, "llama_startup_timeout": i.LlamaStartupTimeout, "embed_timeout": i.EmbedTimeout,
		"embed_http_timeout": i.EmbedHTTPTimeout, "pdf_timeout": i.PDFTimeout,
	} {
		if d < time.Millisecond || d > time.Hour {
			return fmt.Errorf("integrations.%s: от 1ms до 1h", key)
		}
	}
	if i.MaxFileBytes < 1 || i.MaxFileBytes > 64<<20 {
		return errors.New("integrations.max_file_bytes: от 1 до 67108864")
	}
	if i.TreeMaxBytes < 1 || i.TreeMaxBytes > 256<<20 {
		return errors.New("integrations.tree_max_bytes: от 1 до 268435456")
	}
	if i.TreeMaxFiles < 1 || i.TreeMaxFiles > 65536 {
		return errors.New("integrations.tree_max_files: от 1 до 65536")
	}
	for host, item := range i.PRHosts {
		if item.Provider != "github" && item.Provider != "gitlab" && item.Provider != "gitea" {
			return errors.New("integrations.pr_hosts: provider должен быть github, gitlab или gitea")
		}
		if host != strings.ToLower(host) || !validEndpoint("https://"+host, host) || (item.APIBase != "" && !validEndpoint(item.APIBase, host)) {
			return errors.New("integrations.pr_hosts: ожидается хост в нижнем регистре и HTTPS API на том же хосте и порте без авторизации, запроса и фрагмента")
		}
	}
	if err := checkServer(c.Server); err != nil {
		return err
	}
	return checkAuth(c.Auth)
}

func validEndpoint(raw, host string) bool {
	u, err := url.Parse(raw)
	if err != nil || strings.HasSuffix(host, ":") || strings.Contains(u.Path, "\\") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || n == 443 || strconv.Itoa(n) != port {
			return false
		}
	}
	return u.Scheme == "https" && u.Hostname() != "" && u.Host == host && u.User == nil && !u.ForceQuery && u.RawQuery == "" && u.Fragment == "" && !strings.Contains(raw, "#")
}
