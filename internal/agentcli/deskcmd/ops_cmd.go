package deskcmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/ops"
	"vernier/internal/projectid"
)

func SetupCmd(args []string) (object, error) {
	f := deskclient.Flags("setup")
	dryRun := f.Bool("dry-run", false, "")
	force := f.Bool("force", false, "")
	installBin := f.Bool("install-bin", false, "")
	showDiff := f.Bool("diff", false, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil, errors.New("не удалось определить домашний каталог пользователя")
	}
	return ops.RunSetup(home, *dryRun, *force, *installBin, *showDiff)
}

// DeskInstance is the public subset of a runtime port record. Never expose
// private configuration such as data_dir or accept a URL from disk.
type DeskInstance struct {
	URL          string `json:"url"`
	Port         int    `json:"port"`
	ProjectID    string `json:"project_id,omitempty"`
	ProjectName  string `json:"project_name,omitempty"`
	ProjectSlug  string `json:"project_slug,omitempty"`
	Repo         string `json:"repo"`
	RepoHash     string `json:"repo_hash"`
	RepoFullName string `json:"repo_full_name"`
}

func privateRegistryEntry(info os.FileInfo, mode os.FileMode) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && info.Mode() == mode && (info.IsDir() || stat.Nlink == 1)
}

func readDeskInstance(root *os.Root, name string) (DeskInstance, bool) {
	var rec struct {
		DeskInstance
		PID int32 `json:"pid"`
	}
	before, err := root.Lstat(name)
	if err != nil || !privateRegistryEntry(before, 0o600) {
		return DeskInstance{}, false
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return DeskInstance{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(before, info) || !privateRegistryEntry(info, 0o600) {
		return DeskInstance{}, false
	}
	const limit = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &rec) != nil {
		return DeskInstance{}, false
	}
	if !filepath.IsAbs(rec.Repo) || len(rec.RepoHash) != 64 || rec.RepoHash != projectid.Hash(rec.Repo) ||
		name != rec.RepoHash[:16]+".json" || !deskclient.ValidPort(rec.Port) || rec.PID <= 0 {
		return DeskInstance{}, false
	}
	if err := syscall.Kill(int(rec.PID), 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return DeskInstance{}, false
	}
	rec.URL = deskclient.LocalBaseURL(rec.Port)
	rec.RepoFullName = cmp.Or(strings.TrimSpace(rec.RepoFullName), filepath.Base(rec.Repo))
	return rec.DeskInstance, true
}

// DiscoverDeskInstances lists PID-live local targets without contacting them
// or modifying stale records. The registry must be private and outside Git.
func DiscoverDeskInstances(ctx context.Context) []DeskInstance {
	instances := []DeskInstance{}
	dir := projectid.PortsDir()
	if ctx.Err() != nil || !filepath.IsAbs(dir) {
		return instances
	}
	before, err := os.Lstat(dir)
	if err != nil || !privateRegistryEntry(before, os.ModeDir|0o700) {
		return instances
	}
	if _, inGit := projectid.Resolve(dir); inGit {
		return instances
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return instances
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(info, before) || !privateRegistryEntry(info, os.ModeDir|0o700) {
		return instances
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return instances
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		name := entry.Name()
		if len(name) != 16+len(".json") || !strings.HasSuffix(name, ".json") {
			continue
		}
		if instance, ok := readDeskInstance(root, name); ok {
			instances = append(instances, instance)
		}
	}
	slices.SortStableFunc(instances, func(a, b DeskInstance) int { return cmp.Compare(a.Port, b.Port) })
	return instances
}

// A port can be reused while an older record's PID is still alive. Only
// attribute a target to the registry when the match is unambiguous.
func doctorInstance(c deskclient.Client, headers http.Header, instances []DeskInstance) DeskInstance {
	var match DeskInstance
	if c.IsRemote() {
		return match
	}
	url := c.EffectiveBaseURL()
	hash := strings.TrimSpace(headers.Get(deskclient.HeaderRepoHash))
	project := strings.TrimSpace(headers.Get(deskclient.HeaderProjectID))
	for _, instance := range instances {
		if instance.URL != url || (hash != "" && !strings.EqualFold(instance.RepoHash, hash)) {
			continue
		}
		if project != "" && instance.ProjectID != "" && !strings.EqualFold(instance.ProjectID, project) {
			continue
		}
		if match.URL != "" {
			return DeskInstance{}
		}
		match = instance
	}
	return match
}

func doctorDesk(ctx context.Context, c deskclient.Client) (object, bool) {
	instances := DiscoverDeskInstances(ctx)
	var summary struct {
		Project      string
		RepoFullName string `json:"repo_full_name"`
		Repos        map[string]struct{ Path string }
		Data         struct{ Rev int64 }
	}
	// Capture identity on the same guarded summary request, including after
	// an automatic rebind. A second request could observe a different Desk.
	originalHTTP := c.HTTP
	var headers http.Header
	send := deskclient.Request(func(ctx context.Context, method, path string, data []byte, bearer string) (*http.Response, error) {
		res, err := c.DoDesk(ctx, method, path, data, bearer)
		if res != nil {
			headers = res.Header
		}
		return res, err
	})
	path := deskclient.SummaryStateOptions(0, false).QueryPath()
	err := send.RequestForPart(ctx, http.MethodGet, path, nil, &summary, "")
	if c.HTTP != originalHTTP {
		// This copy owns the transports created by the rebind.
		c.Close()
	}
	if err == nil && summary.Data.Rev < 1 {
		err = errors.New("missing Vernier snapshot revision")
	}
	local := doctorInstance(c, headers, instances)
	fullName := cmp.Or(headers.Get("X-VRN-Repo-Full-Name"), summary.RepoFullName, local.RepoFullName)
	if path := summary.Repos[summary.Project].Path; fullName == "" && filepath.IsAbs(path) {
		fullName = filepath.Base(path)
	}
	check := object{
		"ok":             err == nil,
		"url":            c.EffectiveBaseURL(),
		"project":        cmp.Or(summary.Project, headers.Get(deskclient.HeaderProjectID), local.ProjectName, local.ProjectID, local.ProjectSlug, c.ProjectID),
		"repo_full_name": fullName,
		"instances":      instances,
	}
	if err != nil {
		check["error"] = err.Error()
		if errors.Is(err, deskclient.ErrProjectIsolationMismatch) {
			check["error_code"] = "project_isolation_mismatch"
		}
		return check, false
	}
	check["rev"] = summary.Data.Rev
	return check, true
}

func RunDoctor(ctx context.Context, c deskclient.Client, opts ops.DoctorOptions) object {
	checkDesk := func(ctx context.Context) (object, bool) {
		return doctorDesk(ctx, c)
	}
	return ops.Doctor(ctx, checkDesk, opts)
}

func DoctorCmd(ctx context.Context, c deskclient.Client, args []string) (object, error) {
	f := deskclient.Flags("doctor")
	brownfield := f.Bool("brownfield", false, "")
	garden := f.Bool("garden", false, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	return RunDoctor(ctx, c, ops.DoctorOptions{
		Brownfield: *brownfield,
		Garden:     *garden,
	}), nil
}

func InitCmd(ctx context.Context, args []string) (object, error) {
	f := deskclient.Flags("init")
	dryRun := f.Bool("dry-run", false, "")
	localOnly := f.Bool("local-only", false, "")
	gitHooks := f.Bool("git-hooks", false, "")
	shadow := f.Bool("shadow", false, "")
	port := f.Int("port", 0, "")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	portSet := false
	f.Visit(func(fl *flag.Flag) {
		if fl.Name == "port" {
			portSet = true
		}
	})
	return ops.RunInit(ctx, ".", ops.InitOptions{
		DryRun:    *dryRun,
		LocalOnly: *localOnly,
		GitHooks:  *gitHooks,
		Shadow:    *shadow,
		Port:      *port,
		PortSet:   portSet,
	})
}
