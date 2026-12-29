// Package runtimeconfig loads operator-owned Vernier configuration across
// defaults, runtime.yaml, compat environment variables, and CLI flags (ADR-0065).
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

	koanfyaml "github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/rawbytes"
	"github.com/knadh/koanf/v2"
	"go.yaml.in/yaml/v3"
)

const (
	BackupInterval         = 6 * time.Hour
	BackupKeep             = 5
	BackupTimeout          = 2 * time.Minute
	MigrationIdle          = 15 * time.Minute
	DiskCleanupEnabled     = true
	DiskCleanupThresholdMB = 5120
	DiskCleanupCooldown    = 30 * time.Minute
)

type DiskCleanup struct {
	Enabled     bool          `yaml:"enabled" koanf:"enabled" json:"enabled"`
	ThresholdMB int           `yaml:"threshold_mb" koanf:"threshold_mb" json:"threshold_mb"`
	Cooldown    time.Duration `yaml:"cooldown" koanf:"cooldown" json:"cooldown"`
}

type Backup struct {
	Directory string        `yaml:"directory,omitempty" koanf:"directory" json:"directory,omitempty"`
	Interval  time.Duration `yaml:"interval" koanf:"interval" json:"interval"`
	Keep      int           `yaml:"keep" koanf:"keep" json:"keep"`
	Timeout   time.Duration `yaml:"timeout" koanf:"timeout" json:"timeout"`
}

type Startup struct {
	MigrationIdleTimeout time.Duration `yaml:"migration_idle_timeout" koanf:"migration_idle_timeout" json:"migration_idle_timeout"`
}

type PRHost struct {
	Provider string `yaml:"provider" koanf:"provider" json:"provider"`
	APIBase  string `yaml:"api_base,omitempty" koanf:"api_base" json:"api_base,omitempty"`
}

type Integrations struct {
	JiraTimeout         time.Duration     `yaml:"jira_timeout" koanf:"jira_timeout" json:"jira_timeout"`
	JiraRetryBudget     time.Duration     `yaml:"jira_retry_budget" koanf:"jira_retry_budget" json:"jira_retry_budget"`
	GitRemoteTimeout    time.Duration     `yaml:"git_remote_timeout" koanf:"git_remote_timeout" json:"git_remote_timeout"`
	PRTimeout           time.Duration     `yaml:"pr_timeout" koanf:"pr_timeout" json:"pr_timeout"`
	LlamaStartupTimeout time.Duration     `yaml:"llama_startup_timeout" koanf:"llama_startup_timeout" json:"llama_startup_timeout"`
	EmbedTimeout        time.Duration     `yaml:"embed_timeout" koanf:"embed_timeout" json:"embed_timeout"`
	EmbedHTTPTimeout    time.Duration     `yaml:"embed_http_timeout" koanf:"embed_http_timeout" json:"embed_http_timeout"`
	PDFTimeout          time.Duration     `yaml:"pdf_timeout" koanf:"pdf_timeout" json:"pdf_timeout"`
	MaxFileBytes        int               `yaml:"max_file_bytes" koanf:"max_file_bytes" json:"max_file_bytes"`
	TreeMaxBytes        int               `yaml:"tree_max_bytes" koanf:"tree_max_bytes" json:"tree_max_bytes"`
	TreeMaxFiles        int               `yaml:"tree_max_files" koanf:"tree_max_files" json:"tree_max_files"`
	PRHosts             map[string]PRHost `yaml:"pr_hosts,omitempty" koanf:"pr_hosts" json:"pr_hosts,omitempty"`
}

type Config struct {
	Backup       Backup            `yaml:"backup" koanf:"backup" json:"backup"`
	DiskCleanup  DiskCleanup       `yaml:"disk_cleanup" koanf:"disk_cleanup" json:"disk_cleanup"`
	Startup      Startup           `yaml:"startup" koanf:"startup" json:"startup"`
	Integrations Integrations      `yaml:"integrations" koanf:"integrations" json:"integrations"`
	Server       Server            `yaml:"server,omitempty" koanf:"server" json:"server,omitempty"`
	Auth         Auth              `yaml:"auth,omitempty" koanf:"auth" json:"auth,omitempty"`
	Database     Database          `yaml:"database,omitempty" koanf:"database" json:"database,omitempty"`
	RAG          RAG               `yaml:"rag,omitempty" koanf:"rag" json:"rag,omitempty"`
	Eval         Eval              `yaml:"eval,omitempty" koanf:"eval" json:"eval,omitempty"`
	Git          Git               `yaml:"git,omitempty" koanf:"git" json:"git,omitempty"`
	Plugins      Plugins           `yaml:"plugins,omitempty" koanf:"plugins" json:"plugins,omitempty"`
	Coordinator  Coordinator       `yaml:"coordinator,omitempty" koanf:"coordinator" json:"coordinator,omitempty"`
	Logging      Logging           `yaml:"logging,omitempty" koanf:"logging" json:"logging,omitempty"`
	Sources      map[string]string `yaml:"-" koanf:"-" json:"-"`
}

func Defaults() Config {
	return Config{
		Backup: Backup{Interval: BackupInterval, Keep: BackupKeep, Timeout: BackupTimeout},
		DiskCleanup: DiskCleanup{
			Enabled:     DiskCleanupEnabled,
			ThresholdMB: DiskCleanupThresholdMB,
			Cooldown:    DiskCleanupCooldown,
		},
		Startup: Startup{MigrationIdleTimeout: MigrationIdle},
		Integrations: Integrations{
			JiraTimeout: 5 * time.Second, JiraRetryBudget: 8 * time.Second, GitRemoteTimeout: time.Minute, PRTimeout: 10 * time.Second,
			LlamaStartupTimeout: 30 * time.Second, EmbedTimeout: time.Minute, EmbedHTTPTimeout: 8 * time.Second, PDFTimeout: 15 * time.Second,
			MaxFileBytes: 10 << 20, TreeMaxBytes: 64 << 20, TreeMaxFiles: 16384,
		},
		Database: Database{Mode: "auto"},
		RAG:      RAG{VectorBackend: "auto"},
		Logging:  Logging{Level: "info", Format: "text"},
		Sources:  make(map[string]string),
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
	snap, err := LoadSnapshot(LoadOptions{Project: project})
	if err != nil {
		return Config{}, err
	}
	return snap.Config, nil
}

type document struct {
	Config   `yaml:",inline"`
	Projects map[string]struct {
		Backup yaml.Node `yaml:"backup"`
	} `yaml:"projects"`
}

func parse(data []byte, project string) (Config, error) {
	cfg, _, _, err := parseWithOptions(data, project, os.LookupEnv, nil)
	return cfg, err
}

func parseWithOptions(
	data []byte,
	project string,
	lookup func(string) (string, bool),
	flags map[string]FlagOverride,
) (Config, map[string]Provenance, []CompatWarning, error) {
	doc := document{Config: Defaults()}
	prov := defaultProvenance()

	if len(bytes.TrimSpace(data)) > 0 {
		if err := decodeAndVerifyYAML(data, &doc, prov); err != nil {
			return Config{}, nil, nil, err
		}
	}
	if err := validate(doc.Config); err != nil {
		return Config{}, nil, nil, err
	}
	if err := applyProjectOverrides(&doc, project, prov); err != nil {
		return Config{}, nil, nil, err
	}
	warnings, err := applyEnvOverrides(&doc.Config, prov, lookup)
	if err != nil {
		return Config{}, nil, nil, err
	}
	if err := applyFlagOverrides(&doc.Config, prov, flags); err != nil {
		return Config{}, nil, nil, err
	}
	if err := validate(doc.Config); err != nil {
		return Config{}, nil, nil, err
	}
	return doc.Config, prov, warnings, nil
}

func decodeAndVerifyYAML(data []byte, doc *document, prov map[string]Provenance) error {
	var node yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&node); err == io.EOF {
		return nil
	} else if err != nil || len(node.Content) != 1 || node.Content[0].Kind != yaml.MappingNode || dec.Decode(new(yaml.Node)) != io.EOF {
		return errors.New("ожидается один документ YAML с именованными полями")
	}
	if err := recordSources(node.Content[0], "", doc.Sources, prov, 0); err != nil {
		return err
	}
	// Load through koanf/v2 to validate and normalize the YAML tree on top of koanf's parser.
	k := koanf.New(".")
	if err := k.Load(rawbytes.Provider(data), koanfyaml.Parser()); err != nil {
		return fmt.Errorf("ошибка параметров: %w", err)
	}
	// Strict schema decoding rejects unknown fields, duplicate keys, and bad duration literals.
	if err := strict(data, doc); err != nil {
		return err
	}
	syncSharedFields(&doc.Config, prov)
	return nil
}

func applyProjectOverrides(doc *document, project string, prov map[string]Provenance) error {
	base := doc.Backup
	for id, override := range doc.Projects {
		if strings.TrimSpace(id) == "" || override.Backup.Kind != yaml.MappingNode {
			return errors.New("projects: укажите идентификатор проекта и backup")
		}
		merged := base
		raw, err := yaml.Marshal(&override.Backup)
		if err != nil {
			return err
		}
		if err = strict(raw, &merged); err != nil {
			return fmt.Errorf("projects.%s.backup: %w", id, err)
		}
		if err = checkBackup(merged); err != nil {
			return fmt.Errorf("projects.%s: %w", id, err)
		}
		if id == project {
			doc.Backup = merged
			for i := 0; i < len(override.Backup.Content); i += 2 {
				key := "backup." + override.Backup.Content[i].Value
				src := "projects." + id
				doc.Sources[key] = src
				if prov != nil {
					prov[key] = Provenance{
						Key:    key,
						Kind:   SourceProject,
						Source: src,
						Secret: IsSecretKey(key),
					}
				}
			}
		}
	}
	return nil
}

func strict(raw []byte, dst any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("ошибка параметров: %w", err)
	}
	return nil
}

func recordSources(node *yaml.Node, path string, src map[string]string, prov map[string]Provenance, depth int) error {
	if node.Kind == yaml.SequenceNode {
		if depth > 5 {
			return fmt.Errorf("строка %d: недопустимое поле", node.Line)
		}
		for _, item := range node.Content {
			if item.Kind != yaml.ScalarNode || item.Tag == "!!null" {
				return fmt.Errorf("%s: ожидается значение", path)
			}
		}
		recordFileSource(path, src, prov)
		return nil
	}
	if node.Kind != yaml.MappingNode {
		if node.Kind != yaml.ScalarNode || node.Tag == "!!null" {
			return fmt.Errorf("%s: ожидается значение", path)
		}
		recordFileSource(path, src, prov)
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
		if err := recordSources(node.Content[i+1], name, src, prov, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func recordFileSource(path string, src map[string]string, prov map[string]Provenance) {
	if strings.HasPrefix(path, "projects.") {
		return
	}
	src[path] = "runtime.yaml"
	if prov != nil {
		prov[path] = Provenance{
			Key:    path,
			Kind:   SourceFile,
			Source: string(SourceFile),
			Secret: IsSecretKey(path),
		}
	}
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

func checkDiskCleanup(d DiskCleanup) error {
	if d.ThresholdMB < 1 || d.ThresholdMB > 1<<20 {
		return errors.New("disk_cleanup.threshold_mb: от 1 до 1048576")
	}
	if d.Cooldown < time.Second || d.Cooldown > 7*24*time.Hour {
		return errors.New("disk_cleanup.cooldown: от 1s до 168h")
	}
	return nil
}

func validate(c Config) error {
	if err := checkBackup(c.Backup); err != nil {
		return err
	}
	if err := checkDiskCleanup(c.DiskCleanup); err != nil {
		return err
	}
	if d := c.Startup.MigrationIdleTimeout; d < time.Second || d > 24*time.Hour || d%time.Millisecond != 0 {
		return errors.New("startup.migration_idle_timeout: от 1s до 24h с точностью до миллисекунд")
	}
	if err := checkIntegrations(c.Integrations); err != nil {
		return err
	}
	if err := checkServer(c.Server); err != nil {
		return err
	}
	if err := checkAuth(c.Auth); err != nil {
		return err
	}
	return validateSubconfigs(c)
}

func checkIntegrations(i Integrations) error {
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
	return nil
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
