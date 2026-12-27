package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/plugins"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const (
	// DefaultGitHubPluginID is the canonical manifest ID of vrn-plugin-github.
	DefaultGitHubPluginID = "vrn-plugin-github"
	// CapabilitySignalGitHub identifies GitHub Issues signal mapping & polling capability.
	CapabilitySignalGitHub    pluginapi.Capability = "signal.github"
	githubMethodPollIssues                         = "github/poll_issues"
	defaultGitHubPollInterval                      = 60 * time.Second
	defaultGitHubMaxBackoff                        = 5 * time.Minute
	defaultGitHubMaxDedup                          = 2048
	defaultGitHubPollLimit                         = 100
)

type (
	GitHubSignalAuthor struct {
		Label string `json:"label"`
		Kind  string `json:"kind,omitempty"`
	}
	GitHubSignalV1 struct {
		Schema   string             `json:"schema"`
		Op       string             `json:"op"`
		Item     string             `json:"item"`
		Revision string             `json:"revision"`
		Replaces string             `json:"replaces"`
		Thread   string             `json:"thread,omitempty"`
		Title    string             `json:"title,omitempty"`
		Text     string             `json:"text,omitempty"`
		Author   GitHubSignalAuthor `json:"author,omitzero"`
		Path     string             `json:"path,omitempty"`
	}
	GitHubPollIssuesParams struct {
		Repository          string   `json:"repository,omitempty"`
		Since               string   `json:"since,omitempty"`
		Labels              []string `json:"labels,omitempty"`
		IncludeComments     bool     `json:"include_comments,omitempty"`
		PublishedCommentIDs []string `json:"published_comment_ids,omitempty"`
		Limit               int      `json:"limit,omitempty"`
	}
	GitHubPollIssuesResult struct {
		Signals    []GitHubSignalV1 `json:"signals"`
		NextSince  string           `json:"next_since,omitempty"`
		Skipped    int              `json:"skipped,omitempty"`
		Repository string           `json:"repository,omitempty"`
	}
	GitHubBridgeConfig struct {
		PluginID, Repository     string
		Labels                   []string
		IncludeComments          bool
		PollInterval, MaxBackoff time.Duration
		MaxDedup, PollLimit      int
		PublishedCommentIDs      func(context.Context) []string
		Now                      func() time.Time
	}
	GitHubBridgeStats struct {
		Polls, Delivered, Duplicates, Errors int64
		LastPollAt                           time.Time `json:"last_poll_at,omitzero"`
		LastError                            string    `json:"last_error,omitempty"`
		Since                                string    `json:"since,omitempty"`
	}
	GitHubRPCInvoker interface {
		Call(ctx context.Context, method string, params any, out any) error
	}
	GitHubPluginClient interface {
		PollIssues(ctx context.Context, pluginID string, params GitHubPollIssuesParams) (GitHubPollIssuesResult, error)
	}
	GitHubSignalSink interface {
		DeliverGitHubSignal(ctx context.Context, repository string, sig GitHubSignalV1) error
	}
	GitHubSignalSinkFunc func(ctx context.Context, repository string, sig GitHubSignalV1) error
	GitHubClientFactory  func(reg *plugins.Registry, cfg GitHubBridgeConfig) (GitHubPluginClient, func(context.Context) error, error)
	githubRuntimeState   struct {
		mu                       sync.Mutex
		sink                     GitHubSignalSink
		clientFactory            GitHubClientFactory
		publishedCommentIDs      func(context.Context) []string
		bridge                   *GitHubBridge
		cleanup                  func(context.Context) error
		pollInterval, maxBackoff time.Duration
	}
	registryGitHubClient struct{ rpc GitHubRPCInvoker }
	liveGitHubRPC        struct {
		mu                       sync.Mutex
		disc                     plugins.DiscoveredPlugin
		expectedSHA, scratchRoot string
		config                   map[string]any
		openSecrets              func() (map[string]string, error)
		client                   *plugins.Client
		scratchDir               string
		closed                   bool
	}
	// GitHubBridge supervises periodic polling of vrn-plugin-github with 2D IFC
	// egress sanitization, bounded (item, revision) deduplication, and backoff.
	GitHubBridge struct {
		pluginID, repository     string
		labels                   []string
		includeComments          bool
		pollInterval, maxBackoff time.Duration
		maxDedup, pollLimit      int
		client                   GitHubPluginClient
		sink                     GitHubSignalSink
		publishedCommentIDs      func(context.Context) []string
		now                      func() time.Time
		mu                       sync.Mutex
		since                    string
		seen                     map[string]struct{}
		seenOrder                []string
		stats                    GitHubBridgeStats
		running                  bool
		lifeCtx                  context.Context
		lifeCancel               context.CancelFunc
		done                     chan struct{}
	}
)

func (f GitHubSignalSinkFunc) DeliverGitHubSignal(ctx context.Context, repository string, sig GitHubSignalV1) error {
	return f(ctx, repository, sig)
}
func NewRegistryGitHubClient(rpc GitHubRPCInvoker) GitHubPluginClient {
	return &registryGitHubClient{rpc: rpc}
}
func (c *registryGitHubClient) PollIssues(ctx context.Context, pluginID string, params GitHubPollIssuesParams) (GitHubPollIssuesResult, error) {
	if c == nil || c.rpc == nil {
		return GitHubPollIssuesResult{}, fmt.Errorf("github bridge: RPC invoker unavailable for %s", cmp.Or(strings.TrimSpace(pluginID), DefaultGitHubPluginID))
	}
	var res GitHubPollIssuesResult
	return res, c.rpc.Call(ctx, githubMethodPollIssues, params, &res)
}

// NewGitHubBridge constructs a fail-closed GitHubBridge poller.
func NewGitHubBridge(client GitHubPluginClient, sink GitHubSignalSink, cfg GitHubBridgeConfig) (*GitHubBridge, error) {
	if client == nil || sink == nil {
		return nil, errors.New("github bridge: client and sink are required")
	}
	repo := strings.TrimSpace(cfg.Repository)
	if repo == "" {
		return nil, errors.New("github bridge: repository is required")
	}
	pollInterval := cmp.Or(max(cfg.PollInterval, 0), defaultGitHubPollInterval)
	maxBackoff := max(cmp.Or(max(cfg.MaxBackoff, 0), defaultGitHubMaxBackoff), pollInterval)
	maxDedup := cmp.Or(max(cfg.MaxDedup, 0), defaultGitHubMaxDedup)
	pollLimit := cmp.Or(max(cfg.PollLimit, 0), defaultGitHubPollLimit)
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	labels := make([]string, 0, len(cfg.Labels))
	for _, l := range cfg.Labels {
		if trimmed := strings.TrimSpace(l); trimmed != "" {
			labels = append(labels, trimmed)
		}
	}
	return &GitHubBridge{
		pluginID: cmp.Or(strings.TrimSpace(cfg.PluginID), DefaultGitHubPluginID), repository: repo,
		labels: labels, includeComments: cfg.IncludeComments, pollInterval: pollInterval,
		maxBackoff: maxBackoff, maxDedup: maxDedup, pollLimit: pollLimit, client: client, sink: sink,
		publishedCommentIDs: cfg.PublishedCommentIDs, now: nowFn, seen: make(map[string]struct{}, min(maxDedup, 128)),
	}, nil
}

func (b *GitHubBridge) Repository() string {
	if b == nil {
		return ""
	}
	return b.repository
}
func (b *GitHubBridge) Stats() GitHubBridgeStats {
	if b == nil {
		return GitHubBridgeStats{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// PollOnce executes one poll cycle against vrn-plugin-github, sanitizes and
// deduplicates each Signal v1 envelope, and delivers new signals to the sink.
func (b *GitHubBridge) PollOnce(ctx context.Context) (int, error) {
	ctx = cmp.Or(ctx, context.Background())
	b.mu.Lock()
	since := b.since
	b.stats.Polls++
	b.stats.LastPollAt = b.now().UTC()
	b.mu.Unlock()
	var publishedIDs []string
	if b.publishedCommentIDs != nil {
		publishedIDs = b.publishedCommentIDs(ctx)
	}
	res, err := b.client.PollIssues(ctx, b.pluginID, GitHubPollIssuesParams{
		Repository: b.repository, Since: since, Labels: slices.Clone(b.labels),
		IncludeComments: b.includeComments, PublishedCommentIDs: publishedIDs, Limit: b.pollLimit,
	})
	if err != nil {
		b.recordPollErr(err)
		return 0, err
	}
	repo, delivered, firstErr := cmp.Or(strings.TrimSpace(res.Repository), b.repository), 0, error(nil)
	for _, rawSig := range res.Signals {
		if ctx.Err() != nil {
			return delivered, ctx.Err()
		}
		sig, ok := sanitizeGitHubSignal(rawSig)
		if !ok {
			continue
		}
		dedupKey := sig.Item + "\x00" + sig.Revision
		if b.checkDuplicate(dedupKey) {
			continue
		}
		if err := b.sink.DeliverGitHubSignal(ctx, repo, sig); err != nil {
			b.recordPollErr(err)
			firstErr = cmp.Or(firstErr, err)
			continue
		}
		b.markDelivered(dedupKey)
		delivered++
	}
	if firstErr == nil {
		b.mu.Lock()
		if next := strings.TrimSpace(res.NextSince); next != "" {
			b.since, b.stats.Since = next, next
		}
		b.stats.LastError = ""
		b.mu.Unlock()
	}
	return delivered, firstErr
}

func (b *GitHubBridge) Start(ctx context.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.running {
		lifeCtx, cancel := context.WithCancel(cmp.Or(ctx, context.Background()))
		b.running, b.lifeCtx, b.lifeCancel, b.done = true, lifeCtx, cancel, make(chan struct{})
		go b.pollLoop(lifeCtx, b.done)
	}
}
func (b *GitHubBridge) Stop(ctx context.Context) error {
	b.mu.Lock()
	cancel, done, running := b.lifeCancel, b.done, b.running
	b.running, b.lifeCtx, b.lifeCancel, b.done = false, nil, nil, nil
	b.mu.Unlock()
	if !running {
		return nil
	}
	cancel()
	if ctx != nil && ctx.Done() != nil {
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			<-done
			return ctx.Err()
		}
	}
	<-done
	return nil
}
func (b *GitHubBridge) pollLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	backoff := b.pollInterval
	for ctx.Err() == nil {
		wait := b.pollInterval
		if _, err := b.PollOnce(ctx); ctx.Err() != nil {
			return
		} else if err != nil {
			cleanErr, _ := plugins.SanitizeEgressText(err.Error())
			log.Printf("github bridge: poll failed: %s", cleanErr)
			wait, backoff = backoff, min(backoff*2, b.maxBackoff)
		} else {
			backoff = b.pollInterval
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
func (b *GitHubBridge) checkDuplicate(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.seen[key]
	if ok {
		b.stats.Duplicates++
	}
	return ok
}
func (b *GitHubBridge) markDelivered(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.seen[key]; !exists {
		if len(b.seenOrder) >= b.maxDedup {
			delete(b.seen, b.seenOrder[0])
			b.seenOrder = b.seenOrder[1:]
		}
		b.seen[key] = struct{}{}
		b.seenOrder = append(b.seenOrder, key)
	}
	b.stats.Delivered++
}
func (b *GitHubBridge) recordPollErr(err error) {
	clean, _ := plugins.SanitizeEgressText(err.Error())
	b.mu.Lock()
	b.stats.Errors++
	b.stats.LastError = clean
	b.mu.Unlock()
}
func sanitizeGitHubSignal(raw GitHubSignalV1) (GitHubSignalV1, bool) {
	item, rev := strings.TrimSpace(raw.Item), strings.TrimSpace(raw.Revision)
	op := strings.ToLower(strings.TrimSpace(raw.Op))
	schema := cmp.Or(strings.TrimSpace(raw.Schema), "signal.v1")
	if item == "" || rev == "" || (op != "observe" && op != "withdraw") || schema != "signal.v1" {
		return GitHubSignalV1{}, false
	}
	clean := func(s string) string { c, _ := plugins.SanitizeEgressText(s); return c }
	return GitHubSignalV1{
		Schema: schema, Op: op, Item: clean(item), Revision: clean(rev),
		Replaces: clean(strings.TrimSpace(raw.Replaces)), Thread: clean(strings.TrimSpace(raw.Thread)),
		Title: clean(strings.TrimSpace(raw.Title)), Text: clean(raw.Text),
		Author: GitHubSignalAuthor{Label: clean(strings.TrimSpace(raw.Author.Label)), Kind: clean(strings.TrimSpace(raw.Author.Kind))},
		Path:   clean(strings.TrimSpace(raw.Path)),
	}, true
}

func (rt *Runtime) SetGitHubSignalSink(sink GitHubSignalSink) { rt.updateGitHubState(func() { rt.gh.sink = sink }) }
func (rt *Runtime) SetGitHubClientFactory(factory GitHubClientFactory) { rt.updateGitHubState(func() { rt.gh.clientFactory = factory }) }
func (rt *Runtime) SetGitHubPollTiming(pollInterval, maxBackoff time.Duration) { rt.updateGitHubState(func() { rt.gh.pollInterval, rt.gh.maxBackoff = pollInterval, maxBackoff }) }
func (rt *Runtime) SetGitHubPublishedCommentIDs(fn func(context.Context) []string) { rt.updateGitHubState(func() { rt.gh.publishedCommentIDs = fn }) }
func (rt *Runtime) updateGitHubState(fn func()) {
	if rt != nil {
		rt.mu.Lock()
		fn()
		rt.mu.Unlock()
		rt.reconcileGitHubBridge()
	}
}
func (rt *Runtime) GitHubBridge() *GitHubBridge {
	if rt == nil {
		return nil
	}
	rt.gh.mu.Lock()
	defer rt.gh.mu.Unlock()
	return rt.gh.bridge
}
func (rt *Runtime) reconcileGitHubIfMatch(id string) {
	if id == DefaultGitHubPluginID {
		rt.reconcileGitHubBridge()
	}
}
func (rt *Runtime) stopGitHubBridge(ctx context.Context) error {
	rt.gh.mu.Lock()
	defer rt.gh.mu.Unlock()
	bridge, cleanup := rt.gh.bridge, rt.gh.cleanup
	rt.gh.bridge, rt.gh.cleanup = nil, nil
	var err error
	if bridge != nil {
		err = bridge.Stop(ctx)
	}
	if cleanup != nil {
		err = cmp.Or(err, cleanup(ctx))
	}
	return err
}
func (rt *Runtime) reconcileGitHubBridge() {
	if rt == nil {
		return
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = rt.stopGitHubBridge(stopCtx)
	cancel()
	rt.gh.mu.Lock()
	defer rt.gh.mu.Unlock()
	rt.mu.Lock()
	closed, sink, factory, pubIDs := rt.closed, rt.gh.sink, rt.gh.clientFactory, rt.gh.publishedCommentIDs
	disc, secretBox, projectID, scratchRoot := rt.discovered[DefaultGitHubPluginID], rt.secretBox, rt.projectID, rt.scratchRoot
	pollInt, maxBack := rt.gh.pollInterval, rt.gh.maxBackoff
	var rawCfg map[string]any
	var secretsCopy map[string]persistedPluginSecret
	if cur := rt.state[DefaultGitHubPluginID]; cur != nil {
		rawCfg, secretsCopy = maps.Clone(cur.Config), maps.Clone(cur.Secrets)
	}
	rt.mu.Unlock()
	st, ok := plugins.PluginStatus{}, false
	if !closed && sink != nil && rt.reg != nil {
		st, ok = rt.reg.Get(DefaultGitHubPluginID)
	}
	if !ok || !st.Enabled {
		return
	}
	secList, secErr := rt.reg.ListSecretStatus(DefaultGitHubPluginID)
	hasSecret := secErr == nil && (len(secList) == 0 || slices.ContainsFunc(secList, func(s plugins.SecretStatus) bool { return s.Configured }))
	cfg, cfgOK := buildGitHubBridgeConfig(rawCfg, pollInt, maxBack, pubIDs)
	if !hasSecret || !cfgOK {
		return
	}
	client, cleanup, err := rt.makeGitHubClient(factory, disc, st, rawCfg, cfg, secretBox, projectID, scratchRoot, secretsCopy)
	bridge, bErr := (*GitHubBridge)(nil), error(nil)
	if err == nil && client != nil {
		bridge, bErr = NewGitHubBridge(client, sink, cfg)
	}
	rt.mu.Lock()
	isClosed := rt.closed
	rt.mu.Unlock()
	if err != nil || bErr != nil || bridge == nil || isClosed {
		if cleanup != nil {
			_ = cleanup(context.Background())
		}
		return
	}
	bridge.Start(context.Background())
	rt.gh.bridge, rt.gh.cleanup = bridge, cleanup
}
func (rt *Runtime) makeGitHubClient(factory GitHubClientFactory, disc plugins.DiscoveredPlugin, st plugins.PluginStatus, rawCfg map[string]any, cfg GitHubBridgeConfig, secretBox *plugins.SecretBox, projectID, scratchRoot string, persisted map[string]persistedPluginSecret) (GitHubPluginClient, func(context.Context) error, error) {
	if factory != nil {
		return factory(rt.reg, cfg)
	}
	if !disc.Executable || disc.BinaryPath == "" || st.BinarySHA256 == "" {
		return nil, nil, nil
	}
	rpc := &liveGitHubRPC{
		disc: disc, expectedSHA: st.BinarySHA256, scratchRoot: scratchRoot, config: filterNonSecretConfig(rawCfg, disc.Manifest),
		openSecrets: func() (map[string]string, error) {
			return openPersistedGitHubSecrets(secretBox, projectID, persisted)
		},
	}
	return NewRegistryGitHubClient(rpc), rpc.Close, nil
}
func openPersistedGitHubSecrets(secretBox *plugins.SecretBox, projectID string, persisted map[string]persistedPluginSecret) (map[string]string, error) {
	if len(persisted) == 0 {
		return map[string]string{}, nil
	}
	if secretBox == nil {
		return nil, plugins.ErrSecretBoxUnavailable
	}
	out := make(map[string]string, len(persisted))
	for key, sec := range persisted {
		plain, err := secretBox.OpenSecret(projectID, DefaultGitHubPluginID, key, security.EncryptedSecret{KeyID: sec.KeyID, Nonce: sec.Nonce, Ciphertext: sec.Ciphertext})
		if err != nil {
			clear(out)
			return nil, err
		}
		out[key] = plain
	}
	return out, nil
}
func buildGitHubBridgeConfig(cfg map[string]any, pollInterval, maxBackoff time.Duration, pubIDs func(context.Context) []string) (GitHubBridgeConfig, bool) {
	if enabled, ok := cfg["poll_enabled"].(bool); ok && !enabled {
		return GitHubBridgeConfig{}, false
	}
	repo := strings.TrimSpace(fmt.Sprint(cmp.Or(cfg["repository"], any(""))))
	if repo == "" || !strings.Contains(repo, "/") {
		return GitHubBridgeConfig{}, false
	}
	if pollInterval <= 0 {
		switch v := cfg["poll_interval_seconds"].(type) {
		case float64:
			pollInterval = time.Duration(max(v, 0)) * time.Second
		case int:
			pollInterval = time.Duration(max(v, 0)) * time.Second
		}
	}
	includeComments := true
	if v, ok := cfg["include_comments"].(bool); ok {
		includeComments = v
	}
	var labels []string
	for _, key := range []string{"poll_labels", "labels"} {
		if len(labels) == 0 {
			labels = extractStringList(cfg[key])
		}
	}
	return GitHubBridgeConfig{PluginID: DefaultGitHubPluginID, Repository: repo, Labels: labels, IncludeComments: includeComments, PollInterval: pollInterval, MaxBackoff: maxBackoff, PublishedCommentIDs: pubIDs}, true
}
func extractStringList(raw any) []string {
	var out []string
	if strs, ok := raw.([]string); ok {
		for _, s := range strs {
			if t := strings.TrimSpace(s); t != "" {
				out = append(out, t)
			}
		}
	} else if items, ok := raw.([]any); ok {
		for _, it := range items {
			if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	return out
}
func (r *liveGitHubRPC) Call(ctx context.Context, method string, params, out any) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return plugins.ErrTransportClosed
	}
	if r.client != nil {
		select {
		case <-r.client.Done():
			r.resetLocked()
		default:
		}
	}
	client, err := r.client, error(nil)
	if client == nil {
		client, err = r.spawnLocked(ctx)
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	if err = client.Call(ctx, method, params, out); err != nil && (errors.Is(err, plugins.ErrTransportClosed) || errors.Is(err, plugins.ErrProtocol)) {
		r.mu.Lock()
		if r.client == client {
			r.resetLocked()
		}
		r.mu.Unlock()
	}
	return err
}
func (r *liveGitHubRPC) spawnLocked(ctx context.Context) (*plugins.Client, error) {
	secrets, err := r.openSecrets()
	if err != nil {
		return nil, err
	}
	defer clear(secrets)
	if r.scratchRoot != "" {
		_ = os.MkdirAll(r.scratchRoot, 0o700)
	}
	scratchDir, err := os.MkdirTemp(r.scratchRoot, "gh-bridge-*")
	if err != nil {
		return nil, err
	}
	var sandbox *plugins.SandboxSpec
	if r.disc.Manifest != nil {
		sandbox = &plugins.SandboxSpec{PluginDir: filepath.Dir(r.disc.BinaryPath), ScratchDir: scratchDir, NetworkMode: map[bool]string{true: "allowlist", false: "none"}[len(r.disc.Manifest.Permissions.Network) > 0], AllowedHosts: slices.Clone(r.disc.Manifest.Permissions.Network)}
	}
	proc, err := plugins.SpawnProcess(context.Background(), plugins.SpawnConfig{PluginID: DefaultGitHubPluginID, BinaryPath: r.disc.BinaryPath, ScratchDir: scratchDir, ExpectedSHA256: r.expectedSHA, RequirePin: true, Sandbox: sandbox, Secrets: secrets})
	if err != nil {
		_ = os.RemoveAll(scratchDir)
		return nil, err
	}
	client := plugins.NewProcessClient(proc)
	initCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), 15*time.Second)
	_, err = client.Initialize(initCtx, pluginapi.InitializeParams{ProtocolVersion: pluginapi.ProtocolVersion, PluginID: DefaultGitHubPluginID, Config: r.config, TempDir: scratchDir, HostInfo: &pluginapi.HostInfo{Name: "vernier", Version: "1"}})
	cancel()
	if err != nil {
		_ = client.Close()
		_ = os.RemoveAll(scratchDir)
		return nil, err
	}
	r.client, r.scratchDir = client, scratchDir
	return client, nil
}
func (r *liveGitHubRPC) resetLocked() {
	if r.client != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		_, _ = r.client.Shutdown(shutCtx)
		cancel()
		_ = r.client.Close()
		r.client = nil
	}
	if r.scratchDir != "" {
		_ = os.RemoveAll(r.scratchDir)
		r.scratchDir = ""
	}
}
func (r *liveGitHubRPC) Close(_ context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.resetLocked()
	return nil
}
