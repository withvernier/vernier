package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/vernieruri"
)

var openURIBrowserURLFn = openURIBrowserURL

func isOpenURI(raw string) bool {
	scheme, _, _ := strings.Cut(strings.TrimSpace(raw), ":")
	switch strings.ToLower(scheme) {
	case "vernier", "viking", "rag":
		return true
	default:
		return false
	}
}

func (c *OpenCmd) runURI(ctx context.Context, opts deskclient.TargetOptions, out io.Writer) error {
	target, err := openURIURL(c.Section, opts, deskclient.LoadCLIConfig, deskclient.LiveRuntimePorts)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, target); err != nil || c.Print {
		return err
	}
	return openURIBrowserURLFn(ctx, target)
}

func openURIBrowserURL(ctx context.Context, target string) error {
	if runtime.GOOS == "windows" {
		// Pass the URL directly to the system handler. cmd would expand percent escapes.
		return exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", target).Start()
	}
	return openBrowserURLFn(ctx, target)
}

func openURIURL(raw string, opts deskclient.TargetOptions, loadConfig func() (deskclient.CLIConfig, error), livePorts func() []deskclient.RuntimePortRecord) (string, error) {
	parsed, err := vernieruri.Parse(raw)
	if err != nil {
		// ParseLegacy rejects a structural marker in a vernier URI.
		legacy, err := vernieruri.ParseLegacy(raw)
		if err != nil {
			return "", err
		}
		return openLegacyURIURL(raw, legacy, opts, loadConfig, livePorts)
	}

	base, err := openURIBase(parsed.Authority, parsed.Project, opts, loadConfig, livePorts)
	if err != nil {
		return "", err
	}
	return openResourceURL(base, parsed)
}

func openResourceURL(base string, parsed vernieruri.ParsedURI) (string, error) {
	if parsed.View != "" || (parsed.Tier != "" && parsed.Kind != vernieruri.File) {
		return "", vernieruri.InvalidURI
	}
	number := strconv.FormatInt(parsed.ObjectID.Number, 10)
	switch parsed.Kind {
	case vernieruri.Task, vernieruri.Request, vernieruri.Letter, vernieruri.Wave:
		if parsed.Fragment != "" {
			return "", vernieruri.InvalidURI
		}
		switch parsed.Kind {
		case vernieruri.Task:
			// The detail endpoint validates the display prefix against the project.
			if parsed.TaskPrefix != "" {
				return base + "/api/tasks/" + parsed.TaskPrefix + "-" + number, nil
			}
			return base + "/#task-" + number, nil
		case vernieruri.Request:
			return mailSectionURLForBase(base, "review-"+number)
		case vernieruri.Letter:
			return mailSectionURLForBase(base, "msg-"+number)
		default:
			return base + "/api/waves/" + number, nil
		}
	case vernieruri.File, vernieruri.KnowledgeDocument:
		fragment := parsed.Fragment
		parsed.Fragment = ""
		address, err := vernieruri.Display(parsed)
		if err != nil {
			return "", err
		}
		route := "/api/knowledge/doc"
		if parsed.Kind == vernieruri.KnowledgeDocument {
			route = "/api/rag/read"
		}
		return openURIWithQuery(base, route, "uri", address, fragment), nil
	case vernieruri.ADR, vernieruri.Spec, vernieruri.C4Component:
		// Catalog sheets represent the project's default repository at its current tip.
		if parsed.Repository != "" || parsed.Revision.Kind != vernieruri.Current {
			return "", vernieruri.ResourceNotFound
		}
		kind := string(parsed.Kind)
		if parsed.Kind == vernieruri.C4Component {
			kind = "c4"
		}
		return openURIWithQuery(base, "/", "open", kind+":"+parsed.ObjectID.Key, parsed.Fragment), nil
	default:
		return "", vernieruri.ResourceNotFound
	}
}

func openLegacyURIURL(raw string, legacy vernieruri.LegacyAlias, opts deskclient.TargetOptions, loadConfig func() (deskclient.CLIConfig, error), livePorts func() []deskclient.RuntimePortRecord) (string, error) {
	authority := vernieruri.Authority{Kind: vernieruri.AuthoritySelf}
	switch legacy.Kind {
	case vernieruri.LegacyTask, vernieruri.LegacyViking:
		authority.Kind = vernieruri.AuthorityLocal
	case vernieruri.LegacyResult:
		// The MCP connection supplies the audience and channel for this alias.
		return "", vernieruri.InstanceUnknown
	}

	base, err := openURIBase(authority, legacy.Project, opts, loadConfig, livePorts)
	if err != nil {
		return "", err
	}
	switch legacy.Kind {
	case vernieruri.LegacyTask:
		return base + "/#task-" + strconv.FormatInt(legacy.ObjectID.Number, 10), nil
	case vernieruri.LegacyResources, vernieruri.LegacyViking:
		if legacy.ScopeOnly {
			return "", vernieruri.InvalidURI
		}
		_, address, _ := strings.Cut(raw, "://")
		_, path, _ := strings.Cut(address, "/")
		return openURIWithQuery(base, "/api/knowledge/doc", "uri", "vernier://resources/"+path, ""), nil
	case vernieruri.LegacyRAG:
		address, _, _ := strings.Cut(raw, "#")
		return openURIWithQuery(base, "/api/rag/read", "uri", "rag://"+address[len("rag://"):], legacy.Fragment), nil
	default:
		return "", vernieruri.InvalidURI
	}
}

func openURIWithQuery(base, route, key, value, fragment string) string {
	suffix := url.URL{RawQuery: url.Values{key: {value}}.Encode(), Fragment: fragment}
	return base + route + suffix.String()
}

func openURIBase(authority vernieruri.Authority, project string, opts deskclient.TargetOptions, loadConfig func() (deskclient.CLIConfig, error), livePorts func() []deskclient.RuntimePortRecord) (string, error) {
	switch authority.Kind {
	case vernieruri.AuthorityChannel:
		// A Desk browser profile does not bind an MCP connection and audience.
		return "", vernieruri.InstanceUnknown
	case vernieruri.AuthorityLocal:
		return openLocalURIBase(project, opts, livePorts())
	}
	configured, err := openURIProfile(authority, opts, loadConfig)
	if err != nil {
		return "", err
	}
	if configured.URL != "" {
		return openRemoteURIBase(configured, project, opts.Project)
	}
	if authority.Kind != vernieruri.AuthoritySelf {
		return "", vernieruri.InstanceUnknown
	}
	return openLocalURIBase(project, opts, livePorts())
}

func openURIProfile(authority vernieruri.Authority, opts deskclient.TargetOptions, loadConfig func() (deskclient.CLIConfig, error)) (deskclient.ProfileConfig, error) {
	server := strings.TrimSpace(opts.Server)
	if server != "" && (opts.ServerExplicit || !opts.PortExplicit) {
		if authority.Kind == vernieruri.AuthorityInstance ||
			(authority.Kind == vernieruri.AuthorityDNS && !openURIMatchesOrigin(authority, server)) {
			return deskclient.ProfileConfig{}, vernieruri.InstanceUnknown
		}
		return deskclient.ProfileConfig{URL: server}, nil
	}
	profile := strings.TrimSpace(opts.Profile)
	if opts.PortExplicit && profile == "" {
		return deskclient.ProfileConfig{}, nil
	}
	cfg, err := loadConfig()
	if err != nil {
		if authority.Kind != vernieruri.AuthoritySelf {
			return deskclient.ProfileConfig{}, vernieruri.InstanceUnknown
		}
		return deskclient.ProfileConfig{}, err
	}
	if authority.Kind == vernieruri.AuthoritySelf {
		if profile == "" {
			profile = cfg.CurrentProfile
		}
		selected, found := cfg.Profiles[profile]
		if profile != "" && (!found || selected.URL == "") {
			return deskclient.ProfileConfig{}, vernieruri.InstanceUnknown
		}
		return selected, nil
	}
	if authority.Kind == vernieruri.AuthorityInstance {
		// The exact s-UUID profile name registers a stable instance address.
		name := "s-" + authority.Value
		if profile != "" && profile != name {
			return deskclient.ProfileConfig{}, vernieruri.InstanceUnknown
		}
		return cfg.Profiles[name], nil
	}
	var selected deskclient.ProfileConfig
	for name, candidate := range cfg.Profiles {
		if (profile != "" && profile != name) || !openURIMatchesOrigin(authority, candidate.URL) {
			continue
		}
		if selected.URL != "" {
			return deskclient.ProfileConfig{}, vernieruri.InstanceUnknown
		}
		selected = candidate
	}
	return selected, nil
}

func openURIMatchesOrigin(authority vernieruri.Authority, base string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Hostname(), authority.Value) {
		return false
	}
	port := u.Port()
	if authority.Port == 0 {
		return port == "" || port == "443"
	}
	return port == strconv.FormatUint(uint64(authority.Port), 10)
}

func openRemoteURIBase(profile deskclient.ProfileConfig, project, selectedProject string) (string, error) {
	raw := strings.TrimSpace(profile.URL)
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || strings.ContainsAny(raw, "?#") ||
		(u.Scheme != "https" && !deskclient.IsLoopbackURL(raw)) {
		return "", vernieruri.InstanceUnknown
	}

	path := strings.TrimRight(u.Path, "/")
	if u.RawPath != "" || strings.ContainsAny(path, "\\%") {
		return "", vernieruri.InstanceUnknown
	}
	for _, segment := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if (segment == "" && path != "") || segment == "." || segment == ".." {
			return "", vernieruri.InstanceUnknown
		}
	}
	selected := strings.TrimSpace(selectedProject)
	if selected == "" {
		selected = strings.TrimSpace(profile.Project)
	}
	if prefix, tail, found := strings.Cut(path, "/p/"); found && tail != "" && !strings.Contains(tail, "/") {
		path = prefix
		if selected == "" {
			selected = tail
		}
	}
	if project == "" || project == "this" {
		if selected == "" {
			return "", vernieruri.ContextRequired
		}
		project = selected
	} else {
		project = strings.TrimPrefix(project, "id/")
		if selectedProject != "" && project != selected {
			return "", vernieruri.ResourceNotFound
		}
	}
	// The existing Desk HTTP router accepts a single project key.
	if project == "." || project == ".." || strings.ContainsAny(project, "/\\%") {
		return "", vernieruri.ResourceNotFound
	}
	u.Path = path + "/p/" + project
	return u.String(), nil
}

func openLocalURIBase(project string, opts deskclient.TargetOptions, records []deskclient.RuntimePortRecord) (string, error) {
	contextual := project == "" || project == "this"
	selector := strings.TrimPrefix(project, "id/")
	if contextual {
		selector = strings.TrimSpace(opts.Project)
	}
	portPinned := opts.PortExplicit || deskclient.IsEnvVRNPort(opts.Port)
	if contextual && selector == "" && opts.Repo == "" && !portPinned {
		return "", vernieruri.ContextRequired
	}

	var matched deskclient.RuntimePortRecord
	for _, record := range records {
		if record.ProjectID == "" || (portPinned && record.Port != opts.Port) ||
			(selector != "" && selector != record.ProjectID && selector != record.ProjectSlug && selector != record.RepoHash) ||
			(!contextual && opts.Project != "" && opts.Project != record.ProjectID && opts.Project != record.ProjectSlug) ||
			!openURIRepoMatches(opts.Repo, record) {
			continue
		}
		if matched.Port != 0 {
			return "", vernieruri.AmbiguousReference
		}
		matched = record
	}
	if matched.Port == 0 {
		return "", vernieruri.ContextRequired
	}
	// The Desk project prefix prevents a stale registry entry from opening another project.
	return deskclient.LocalBaseURL(matched.Port) + "/p/" + url.PathEscape(matched.ProjectID), nil
}

func openURIRepoMatches(selector string, record deskclient.RuntimePortRecord) bool {
	if selector == "" || selector == record.RepoHash || selector == record.Repo ||
		selector == record.RepoFullName || selector == record.RepoName {
		return true
	}
	return slices.ContainsFunc(record.Repos, func(repo deskclient.RuntimeRepo) bool {
		return selector == repo.RepoHash || selector == repo.Repo || selector == repo.RepoFullName || selector == repo.RepoName
	})
}
