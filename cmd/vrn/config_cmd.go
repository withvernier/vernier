package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"go.yaml.in/yaml/v3"

	"vernier/internal/agentcli"
	"vernier/internal/processenv"
	"vernier/internal/runtimeconfig"
)

func init() {
	if !slices.Contains(publicRootCommands, "config") {
		publicRootCommands = append(publicRootCommands, "config")
	}
}

// knownCLIVRNEnvKeys lists legitimate CLI/hook VRN_* environment variables
// outside runtimeconfig and processenv so env audit avoids false positives.
var knownCLIVRNEnvKeys = []string{
	"VRN_ALLOW_DIRECT_MAIN",
	"VRN_CONFIG_DIR",
	"VRN_DESK_STARTUP_DIR",
	"VRN_HOOK_UNBOUND_MAIN",
	"VRN_MERGE_CHECKS",
	"VRN_PROFILE",
	"VRN_REPO",
	"VRN_RUNTIME_PORTS_DIR",
	"VRN_SKIP_SKILL_DRIFT_HINT",
}

type ConfigCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ConfigCmd) Run(env *ctxRunEnv) error {
	return runConfigCommandEnv(env, c.Args)
}

type configProvenanceView struct {
	Key         string                   `yaml:"key" json:"key"`
	Kind        runtimeconfig.SourceKind `yaml:"kind" json:"kind"`
	Source      string                   `yaml:"source" json:"source"`
	EnvVar      string                   `yaml:"env_var,omitempty" json:"env_var,omitempty"`
	Deprecated  bool                     `yaml:"deprecated,omitempty" json:"deprecated,omitempty"`
	Replacement string                   `yaml:"replacement,omitempty" json:"replacement,omitempty"`
	Secret      bool                     `yaml:"secret,omitempty" json:"secret,omitempty"`
}

type configWarningView struct {
	EnvVar       string `yaml:"env_var" json:"env_var"`
	CanonicalKey string `yaml:"canonical_key" json:"canonical_key"`
	Replacement  string `yaml:"replacement" json:"replacement"`
	Shadowed     bool   `yaml:"shadowed,omitempty" json:"shadowed,omitempty"`
	Message      string `yaml:"message" json:"message"`
}

type configEnvAuditView struct {
	Unknown    []string            `yaml:"unknown,omitempty" json:"unknown,omitempty"`
	Deprecated []configWarningView `yaml:"deprecated,omitempty" json:"deprecated,omitempty"`
}

type configShowOutput struct {
	Config     runtimeconfig.Config   `yaml:"config" json:"config"`
	ConfigPath string                 `yaml:"config_path,omitempty" json:"config_path,omitempty"`
	Project    string                 `yaml:"project,omitempty" json:"project,omitempty"`
	LoadedAt   time.Time              `yaml:"loaded_at" json:"loaded_at"`
	Provenance []configProvenanceView `yaml:"provenance" json:"provenance"`
	Warnings   []configWarningView    `yaml:"warnings,omitempty" json:"warnings,omitempty"`
	EnvAudit   configEnvAuditView     `yaml:"env_audit" json:"env_audit"`
}

type configValidateOutput struct {
	OK              bool                   `yaml:"ok" json:"ok"`
	Strict          bool                   `yaml:"strict,omitempty" json:"strict,omitempty"`
	ConfigPath      string                 `yaml:"config_path,omitempty" json:"config_path,omitempty"`
	Project         string                 `yaml:"project,omitempty" json:"project,omitempty"`
	ProvenanceCount int                    `yaml:"provenance_count,omitempty" json:"provenance_count,omitempty"`
	Provenance      []configProvenanceView `yaml:"provenance,omitempty" json:"provenance,omitempty"`
	Warnings        []configWarningView    `yaml:"warnings,omitempty" json:"warnings,omitempty"`
	UnknownEnv      []string               `yaml:"unknown_env,omitempty" json:"unknown_env,omitempty"`
	DeprecatedEnv   []configWarningView    `yaml:"deprecated_env,omitempty" json:"deprecated_env,omitempty"`
	Error           string                 `yaml:"error,omitempty" json:"error,omitempty"`
}

const configUsageText = `Использование: vrn config <show|validate> [флаги]

Подкоманды:
  show      Показать эффективную конфигурацию с provenance и маскировкой секретов
  validate  Проверить runtime.yaml, значения переменных окружения и устаревшие/неизвестные VRN_*

Флаги:
  --config PATH       Явный путь к файлу runtime.yaml
  --project ID        Применить секцию projects.<id> из runtime.yaml
  --container-mode    Включить или отключить контейнерный режим проверки прав файла
  --json              Вывести результат в формате JSON
  --format FMT        Формат вывода для show: yaml (по умолчанию), json или text
  --strict            Для validate: считать предупреждения о deprecated/unknown VRN_* ошибкой`

func runConfigCommandEnv(env *ctxRunEnv, args []string) error {
	if len(args) == 0 || agentcli.WantsHelp(args) {
		_, err := fmt.Fprintln(env.out, configUsageText)
		return err
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]
	if agentcli.WantsHelp(rest) {
		_, err := fmt.Fprintln(env.out, configUsageText)
		return err
	}
	defaultProject := ""
	if env != nil {
		defaultProject = strings.TrimSpace(env.rawProject)
	}
	switch sub {
	case "show":
		return runConfigShow(rest, defaultProject, os.Environ(), env.out)
	case "validate":
		return runConfigValidate(rest, defaultProject, os.Environ(), env.out)
	default:
		return fmt.Errorf("неизвестная подкоманда config %q; используйте: vrn config <show|validate>", args[0])
	}
}

func runConfigShow(args []string, defaultProject string, environ []string, out io.Writer) error {
	fs := flag.NewFlagSet("config show", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", "", "Явный путь к runtime.yaml")
	project := fs.String("project", defaultProject, "Ключ проекта из секции projects")
	containerMode := fs.Bool("container-mode", false, "Контейнерный режим проверки прав файла")
	asJSON := fs.Bool("json", false, "Вывод в формате JSON")
	format := fs.String("format", "yaml", "Формат вывода: yaml, json, text")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("лишние аргументы для vrn config show: %s", strings.Join(fs.Args(), " "))
	}

	opts := buildConfigLoadOptions(*configPath, *project, fs, *containerMode, environ)
	snap, err := runtimeconfig.LoadSnapshot(opts)
	if err != nil {
		return errors.New(runtimeconfig.SanitizeDSN(err.Error()))
	}

	audit := auditConfigEnvironment(environ)
	payload := buildConfigShowOutput(snap, audit)

	selectedFormat := strings.ToLower(strings.TrimSpace(*format))
	if *asJSON {
		selectedFormat = "json"
	}
	switch selectedFormat {
	case "", "yaml":
		enc := yaml.NewEncoder(out)
		enc.SetIndent(2)
		if err := enc.Encode(payload); err != nil {
			_ = enc.Close()
			return err
		}
		return enc.Close()
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	case "text":
		return writeConfigShowText(out, payload)
	default:
		return fmt.Errorf("неподдерживаемый формат %q (ожидается yaml, json или text)", *format)
	}
}

func runConfigValidate(args []string, defaultProject string, environ []string, out io.Writer) error {
	fs := flag.NewFlagSet("config validate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", "", "Явный путь к runtime.yaml")
	project := fs.String("project", defaultProject, "Ключ проекта из секции projects")
	containerMode := fs.Bool("container-mode", false, "Контейнерный режим проверки прав файла")
	strict := fs.Bool("strict", false, "Считать предупреждения ошибкой валидации")
	asJSON := fs.Bool("json", false, "Вывод в формате JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("лишние аргументы для vrn config validate: %s", strings.Join(fs.Args(), " "))
	}

	opts := buildConfigLoadOptions(*configPath, *project, fs, *containerMode, environ)
	audit := auditConfigEnvironment(environ)
	snap, loadErr := runtimeconfig.LoadSnapshot(opts)

	result := configValidateOutput{
		OK:            loadErr == nil,
		Strict:        *strict,
		ConfigPath:    strings.TrimSpace(*configPath),
		Project:       strings.TrimSpace(*project),
		UnknownEnv:    slices.Clone(audit.Unknown),
		DeprecatedEnv: toConfigWarningViews(audit.Deprecated),
	}
	if loadErr != nil {
		result.Error = runtimeconfig.SanitizeDSN(loadErr.Error())
	} else {
		view := snap.EffectiveView()
		result.ConfigPath = view.ConfigPath
		result.Project = view.Project
		result.Provenance = toConfigProvenanceViews(view.Provenance)
		result.ProvenanceCount = len(result.Provenance)
		result.Warnings = toConfigWarningViews(view.Warnings)
	}

	strictFailed := *strict && (len(result.Warnings) > 0 || len(result.UnknownEnv) > 0 || len(result.DeprecatedEnv) > 0)
	if strictFailed {
		result.OK = false
		if result.Error == "" {
			result.Error = "обнаружены предупреждения конфигурации или окружения в режиме --strict"
		}
	}

	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(result); err != nil {
			return err
		}
	} else {
		writeConfigValidateText(out, result)
	}

	if !result.OK {
		return errors.New(result.Error)
	}
	return nil
}

func buildConfigLoadOptions(configPath, project string, fs *flag.FlagSet, containerMode bool, environ []string) runtimeconfig.LoadOptions {
	var cmPtr *bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "container-mode" {
			cmPtr = runtimeconfig.BoolPtr(containerMode)
		}
	})
	return runtimeconfig.LoadOptions{
		ConfigPath:    strings.TrimSpace(configPath),
		Project:       strings.TrimSpace(project),
		ContainerMode: cmPtr,
		LookupEnv:     lookupFromEnviron(environ),
	}
}

func lookupFromEnviron(environ []string) func(string) (string, bool) {
	if environ == nil {
		return os.LookupEnv
	}
	envMap := make(map[string]string, len(environ))
	for _, entry := range environ {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			envMap[k] = v
		}
	}
	return func(key string) (string, bool) {
		v, ok := envMap[key]
		return v, ok
	}
}

func auditConfigEnvironment(environ []string) runtimeconfig.EnvAuditReport {
	if environ == nil {
		environ = os.Environ()
	}
	return runtimeconfig.AuditEnvironment(environ, runtimeconfig.AuditOptions{
		KnownIPC:     processenv.AllIPCKeys(),
		ExtraAllowed: knownCLIVRNEnvKeys,
	})
}

func buildConfigShowOutput(snap *runtimeconfig.ConfigSnapshot, audit runtimeconfig.EnvAuditReport) configShowOutput {
	view := snap.EffectiveView()
	return configShowOutput{
		Config:     view.Config,
		ConfigPath: view.ConfigPath,
		Project:    view.Project,
		LoadedAt:   view.LoadedAt,
		Provenance: toConfigProvenanceViews(view.Provenance),
		Warnings:   toConfigWarningViews(view.Warnings),
		EnvAudit: configEnvAuditView{
			Unknown:    slices.Clone(audit.Unknown),
			Deprecated: toConfigWarningViews(audit.Deprecated),
		},
	}
}

func toConfigProvenanceViews(in []runtimeconfig.Provenance) []configProvenanceView {
	out := make([]configProvenanceView, 0, len(in))
	for _, p := range in {
		out = append(out, configProvenanceView{
			Key:         p.Key,
			Kind:        p.Kind,
			Source:      p.Source,
			EnvVar:      p.EnvVar,
			Deprecated:  p.Deprecated,
			Replacement: p.Replacement,
			Secret:      p.Secret,
		})
	}
	return out
}

func toConfigWarningViews(in []runtimeconfig.CompatWarning) []configWarningView {
	if len(in) == 0 {
		return nil
	}
	out := make([]configWarningView, 0, len(in))
	for _, w := range in {
		out = append(out, configWarningView{
			EnvVar:       w.EnvVar,
			CanonicalKey: w.CanonicalKey,
			Replacement:  w.Replacement,
			Shadowed:     w.Shadowed,
			Message:      w.Message,
		})
	}
	return out
}

func writeConfigShowText(out io.Writer, payload configShowOutput) error {
	if payload.ConfigPath != "" {
		fmt.Fprintf(out, "Файл конфигурации: %s\n", payload.ConfigPath)
	}
	if payload.Project != "" {
		fmt.Fprintf(out, "Проект:            %s\n", payload.Project)
	}
	fmt.Fprintln(out, "\nПроисхождение ключей (provenance):")
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tSOURCE\tFLAGS")
	for _, p := range payload.Provenance {
		var flags []string
		if p.Secret {
			flags = append(flags, "secret")
		}
		if p.Deprecated {
			flags = append(flags, "deprecated->"+p.Replacement)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", p.Key, p.Source, strings.Join(flags, ","))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(payload.Warnings) > 0 || len(payload.EnvAudit.Unknown) > 0 {
		fmt.Fprintln(out, "\nПредупреждения:")
		for _, w := range payload.Warnings {
			fmt.Fprintf(out, "  - %s\n", w.Message)
		}
		for _, name := range payload.EnvAudit.Unknown {
			fmt.Fprintf(out, "  - неизвестная переменная окружения %s\n", name)
		}
	}
	return nil
}

func writeConfigValidateText(out io.Writer, res configValidateOutput) {
	if res.OK {
		fmt.Fprintln(out, "Конфигурация валидна.")
	} else {
		fmt.Fprintf(out, "Ошибка валидации конфигурации: %s\n", res.Error)
	}
	if res.ConfigPath != "" {
		fmt.Fprintf(out, "Файл конфигурации: %s\n", res.ConfigPath)
	}
	if res.Project != "" {
		fmt.Fprintf(out, "Проект:            %s\n", res.Project)
	}
	if res.ProvenanceCount > 0 {
		fmt.Fprintf(out, "Проверено ключей:  %d\n", res.ProvenanceCount)
	}
	for _, w := range res.DeprecatedEnv {
		fmt.Fprintf(out, "Предупреждение: %s\n", w.Message)
	}
	for _, name := range res.UnknownEnv {
		fmt.Fprintf(out, "Предупреждение: неизвестная переменная окружения %s\n", name)
	}
}
