package pgops

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"vernier/internal/runtimeconfig"
)

// PGMode controls how Vernier locates or bootstraps PostgreSQL 17 binaries.
type PGMode string

const (
	PGModeAuto    PGMode = "auto"
	PGModeSystem  PGMode = "system"
	PGModeManaged PGMode = "managed"

	defaultPGPortableVersion = "17.12.0"
	defaultPGMirrorBaseURL   = "https://repo1.maven.org/maven2/io/zonky/test/postgres"
	maxPGArchiveBytes        = 256 << 20 // 256 MiB safety cap
	maxPGTarEntryBytes       = 128 << 20 // 128 MiB per extracted file
)

// PGResolution describes the resolved PostgreSQL 17 binary directory and its origin.
type PGResolution struct {
	BinDir  string
	Source  string // "env", "bundle", "path", "local", "cache", "managed"
	Version string
}

type pgPortableArtifact struct {
	Platform string
	Version  string
	SHA256   string
}

var pinnedPGPortableArtifacts = map[string]pgPortableArtifact{
	"darwin/arm64": {
		Platform: "darwin-arm64v8",
		Version:  defaultPGPortableVersion,
		SHA256:   "31fcf0b329fa909e050c1bc615bdb0fd6180add1043c2612f5acd5a086449c0b",
	},
	"darwin/amd64": {
		Platform: "darwin-amd64",
		Version:  defaultPGPortableVersion,
		SHA256:   "aa639f96ffc1358a6191364835d93a8739289cee01d95ff1eab54ffe365625a8",
	},
	"linux/amd64": {
		Platform: "linux-amd64",
		Version:  defaultPGPortableVersion,
		SHA256:   "7a8951dc117490f2d4161600836c8b1055306aff86e0a472aad55457651e5cbd",
	},
	"linux/arm64": {
		Platform: "linux-arm64v8",
		Version:  defaultPGPortableVersion,
		SHA256:   "b1b880df7027b711852b6fb64d8ceb4d149e1d02bc5fc7665b6af881c64d0fdc",
	},
}

type pgResolveOptions struct {
	DataDir              string
	ExecutablePath       string
	Mode                 PGMode
	AllowManagedDownload bool
	BinOverride          string
	PathEnv              string
	UseExplicitPathEnv   bool
	CacheDir             string
	MirrorBaseURL        string
	GOOS                 string
	GOARCH               string
	LocalSearchDirs      []string
	ArtifactOverride     *pgPortableArtifact
	HTTPClient           *http.Client
	Config               *runtimeconfig.Database
}

// ParsePGMode validates a PostgreSQL runtime mode string (empty defaults to auto).
func ParsePGMode(raw string) (PGMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(PGModeAuto):
		return PGModeAuto, nil
	case string(PGModeSystem):
		return PGModeSystem, nil
	case string(PGModeManaged):
		return PGModeManaged, nil
	default:
		return "", fmt.Errorf("некорректный режим PostgreSQL %q (доступны: auto, system, managed)", raw)
	}
}

// PGModeFromConfig parses database.mode from runtimeconfig.Database (empty defaults to auto).
func PGModeFromConfig(cfg runtimeconfig.Database) (PGMode, error) {
	return ParsePGMode(cfg.Mode)
}

// PGModeFromEnv parses database.mode via runtimeconfig (defaults to auto).
func PGModeFromEnv() (PGMode, error) {
	cfg, err := loadRuntimeConfig()
	if err != nil {
		return "", err
	}
	return PGModeFromConfig(cfg.Database)
}

func pgAutoDownloadFromConfig(cfg runtimeconfig.Database) bool {
	return runtimeconfig.BoolValue(cfg.AutoDownload, false)
}

func pgNoDownloadFromConfig(cfg runtimeconfig.Database) bool {
	return cfg.AutoDownload != nil && !*cfg.AutoDownload
}

func pgAutoDownloadFromEnv() bool {
	return pgAutoDownloadFromConfig(loadDatabaseConfig())
}

func pgNoDownloadFromEnv() bool {
	return pgNoDownloadFromConfig(loadDatabaseConfig())
}

func normalizePGResolveOptions(opts pgResolveOptions) pgResolveOptions {
	var dbCfg runtimeconfig.Database
	if opts.Config != nil {
		dbCfg = *opts.Config
	} else {
		dbCfg = loadDatabaseConfig()
	}
	if opts.Mode == "" {
		if parsed, err := ParsePGMode(dbCfg.Mode); err == nil {
			opts.Mode = parsed
		} else {
			opts.Mode = PGModeAuto
		}
	}
	if opts.BinOverride == "" {
		opts.BinOverride = strings.TrimSpace(dbCfg.Bin)
	}
	if !opts.UseExplicitPathEnv && opts.PathEnv == "" {
		opts.PathEnv = os.Getenv("PATH")
	}
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.ExecutablePath == "" && opts.GOOS == "darwin" {
		opts.ExecutablePath, _ = os.Executable()
	}
	if opts.GOARCH == "" {
		opts.GOARCH = runtime.GOARCH
	}
	if opts.CacheDir == "" {
		opts.CacheDir = defaultPGCacheDirFromConfig(dbCfg)
	}
	if opts.MirrorBaseURL == "" {
		if mirror := strings.TrimSpace(dbCfg.MirrorURL); mirror != "" {
			opts.MirrorBaseURL = strings.TrimRight(mirror, "/")
		} else {
			opts.MirrorBaseURL = defaultPGMirrorBaseURL
		}
	} else {
		opts.MirrorBaseURL = strings.TrimRight(opts.MirrorBaseURL, "/")
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 3 * time.Minute}
	}
	return opts
}

func defaultPGCacheDirFromConfig(cfg runtimeconfig.Database) string {
	if envDir := strings.TrimSpace(cfg.CacheDir); envDir != "" {
		return envDir
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".vernier", "runtime")
	}
	return filepath.Join(os.TempDir(), "vernier-runtime")
}

// DefaultBinDirs lists local installations checked without PATH or a data directory.
func DefaultBinDirs() []string { return defaultLocalPGDirs(runtime.GOOS, defaultPGMajor) }

func defaultLocalPGDirs(goos string, major int) []string {
	version := strconv.Itoa(major)
	switch goos {
	case "darwin":
		return []string{
			"/opt/homebrew/opt/postgresql@" + version + "/bin",
			"/usr/local/opt/postgresql@" + version + "/bin",
			"/Applications/Postgres.app/Contents/Versions/" + version + "/bin",
			"/opt/homebrew/opt/postgresql/bin",
			"/usr/local/opt/postgresql/bin",
			"/Applications/Postgres.app/Contents/Versions/latest/bin",
		}
	case "linux":
		return []string{
			"/usr/lib/postgresql/" + version + "/bin",
			"/usr/pgsql-" + version + "/bin",
		}
	default:
		return nil
	}
}

func selectPGPortableArtifact(opts pgResolveOptions) (pgPortableArtifact, error) {
	if opts.ArtifactOverride != nil {
		return *opts.ArtifactOverride, nil
	}
	key := opts.GOOS + "/" + opts.GOARCH
	art, ok := pinnedPGPortableArtifacts[key]
	if !ok {
		return pgPortableArtifact{}, fmt.Errorf("нет встроенного портативного PostgreSQL 17 для %s", key)
	}
	return art, nil
}

func managedPGRootDir(cacheDir string, art pgPortableArtifact) string {
	return filepath.Join(cacheDir, fmt.Sprintf("pg-%s-%s", art.Version, art.Platform))
}

func managedPGBinDir(cacheDir string, art pgPortableArtifact) string {
	return filepath.Join(managedPGRootDir(cacheDir, art), "bin")
}

// ToolEnv isolates local PostgreSQL commands from ambient database settings.
func ToolEnv(binDir string) []string {
	pathVal := binDir
	if cur := os.Getenv("PATH"); cur != "" {
		pathVal = binDir + string(os.PathListSeparator) + cur
	}
	home, _ := os.UserHomeDir()
	env := []string{
		"PATH=" + pathVal,
		"HOME=" + home,
		"LC_ALL=C",
	}
	libDir := filepath.Clean(filepath.Join(filepath.Dir(binDir), "lib"))
	if isPrivatePGLibDir(libDir) {
		switch runtime.GOOS {
		case "darwin":
			env = append(env, "DYLD_LIBRARY_PATH="+libDir)
		case "linux":
			env = append(env, "LD_LIBRARY_PATH="+libDir)
		}
	}
	return env
}

func isPrivatePGLibDir(libDir string) bool {
	switch libDir {
	case "/usr/lib", "/usr/local/lib", "/opt/homebrew/lib":
		return false
	}
	fi, err := os.Stat(libDir)
	if err != nil || !fi.IsDir() {
		return false
	}
	for _, pat := range []string{"libpq*.dylib", "libpq.so*"} {
		if matches, err := filepath.Glob(filepath.Join(libDir, pat)); err == nil && len(matches) > 0 {
			return true
		}
	}
	return false
}
