package plugindesk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/url"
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
	// DefaultConfluencePluginID is the canonical manifest ID of vrn-plugin-confluence.
	DefaultConfluencePluginID = "vrn-plugin-confluence"
	// CapabilitySignalConfluence identifies Confluence signal mapping & polling capability.
	CapabilitySignalConfluence    pluginapi.Capability = "signal.confluence"
	confluenceMethodPollUpdates                        = "confluence/poll_updates"
	defaultConfluencePollInterval                      = 60 * time.Second
	defaultConfluenceMaxBackoff                        = 5 * time.Minute
	defaultConfluenceMaxDedup                          = 2048
	defaultConfluencePollLimit                         = 30
)

type (
	ConfluenceSignalAuthor struct {
		Label string `json:"label"`
		Kind  string `json:"kind,omitempty"`
	}
	ConfluenceSignalV1 struct {
		Schema   string                 `json:"schema"`
		Op       string                 `json:"op"`
		Item     string                 `json:"item"`
		Revision string                 `json:"revision"`
		Replaces string                 `json:"replaces"`
		Thread   string                 `json:"thread,omitempty"`
		Title    string                 `json:"title,omitempty"`
		Text     string                 `json:"text,omitempty"`
		Author   ConfluenceSignalAuthor `json:"author,omitzero"`
		Path     string                 `json:"path,omitempty"`
	}
	ConfluencePollUpdatesParams struct {
		SpaceKeys           []string `json:"space_keys,omitempty"`
		Since               string   `json:"since,omitempty"`
		CQLFilter           string   `json:"cql_filter,omitempty"`
		IncludeComments     *bool    `json:"include_comments,omitempty"`
		PublishedCommentIDs []string `json:"published_comment_ids,omitempty"`
		Limit               int      `json:"limit,omitempty"`
	}
	ConfluencePollUpdatesResult struct {
		SpaceKeys   []string             `json:"space_keys,omitempty"`
		Signals     []ConfluenceSignalV1 `json:"signals"`
		NextSince   string               `json:"next_since,omitempty"`
		Skipped     int                  `json:"skipped,omitempty"`
		SkippedEcho int                  `json:"skipped_echo,omitempty"`
	}
	ConfluenceBridgeConfig struct {
		PluginID, BaseURL, CQLFilter string
		SpaceKeys                    []string
		IncludeComments              bool
		PollInterval, MaxBackoff     time.Duration
		MaxDedup, PollLimit          int
		PublishedCommentIDs          func(context.Context) []string
		Now                          func() time.Time
	}
	ConfluenceBridgeStats struct {
		Polls, Delivered, Duplicates, Errors int64
		LastPollAt                           time.Time `json:"last_poll_at,omitzero"`
		LastError                            string    `json:"last_error,omitempty"`
		Since                                string    `json:"since,omitempty"`
	}
	ConfluenceRPCInvoker interface {
		Call(ctx context.Context, method string, params any, out any) error
	}
	ConfluencePluginClient interface {
		PollUpdates(ctx context.Context, pluginID string, params ConfluencePollUpdatesParams) (ConfluencePollUpdatesResult, error)
	}
	ConfluenceSignalSink interface {
		DeliverConfluenceSignal(ctx context.Context, baseURL string, sig ConfluenceSignalV1) error
	}
	ConfluenceSignalSinkFunc func(ctx context.Context, baseURL string, sig ConfluenceSignalV1) error
	ConfluenceClientFactory  func(reg *plugins.Registry, cfg ConfluenceBridgeConfig) (ConfluencePluginClient, func(context.Context) error, error)
	confluenceRuntimeState   struct {
		mu                       sync.Mutex
		sink                     ConfluenceSignalSink
		clientFactory            ConfluenceClientFactory
		publishedCommentIDs      func(context.Context) []string
		bridge                   *ConfluenceBridge
		cleanup                  func(context.Context) error
		pollInterval, maxBackoff time.Duration
	}
	registryConfluenceClient struct{ rpc ConfluenceRPCInvoker }
	liveConfluenceRPC        struct {
		mu                       sync.Mutex
		disc                     plugins.DiscoveredPlugin
		expectedSHA, scratchRoot string
		config                   map[string]any
		openSecrets              func() (map[string]string, error)
		client                   *plugins.Client
		scratchDir               string
		closed                   bool
	}
	// ConfluenceBridge supervises periodic polling of vrn-plugin-confluence with 2D IFC
	// egress sanitization, bounded (item, revision) deduplication, and exponential backoff.
	ConfluenceBridge struct {
		pluginID, baseURL, cqlFilter string
		spaceKeys                    []string
		includeComments              bool
		pollInterval, maxBackoff     time.Duration
		maxDedup, pollLimit          int
		client                       ConfluencePluginClient
		sink                         ConfluenceSignalSink
		publishedCommentIDs          func(context.Context) []string
		now                          func() time.Time
		mu                           sync.Mutex
		since                        string
		seen                         map[string]struct{}
		seenOrder                    []string
		stats                        ConfluenceBridgeStats
		running                      bool
		lifeCtx                      context.Context
		lifeCancel                   context.CancelFunc
		done                         chan struct{}
	}
)

func (f ConfluenceSignalSinkFunc) DeliverConfluenceSignal(ctx context.Context, baseURL string, sig ConfluenceSignalV1) error {
	return f(ctx, baseURL, sig)
}
func NewRegistryConfluenceClient(rpc ConfluenceRPCInvoker) ConfluencePluginClient {
	return &registryConfluenceClient{rpc: rpc}
}
func (c *registryConfluenceClient) PollUpdates(ctx context.Context, pluginID string, params ConfluencePollUpdatesParams) (ConfluencePollUpdatesResult, error) {
	if c == nil || c.rpc == nil {
		return ConfluencePollUpdatesResult{}, fmt.Errorf("confluence bridge: RPC invoker unavailable for %s", cmp.Or(strings.TrimSpace(pluginID), DefaultConfluencePluginID))
	}
	var res ConfluencePollUpdatesResult
	return res, c.rpc.Call(ctx, confluenceMethodPollUpdates, params, &res)
}

// NewConfluenceBridge constructs a fail-closed ConfluenceBridge poller.
func NewConfluenceBridge(client ConfluencePluginClient, sink ConfluenceSignalSink, cfg ConfluenceBridgeConfig) (*ConfluenceBridge, error) {
	if client == nil || sink == nil {
		return nil, errors.New("confluence bridge: client and sink are required")
	}
	baseURL, _, err := normalizeConfluenceBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	pollInterval, maxDedup, pollLimit := cmp.Or(max(cfg.PollInterval, 0), defaultConfluencePollInterval), cmp.Or(max(cfg.MaxDedup, 0), defaultConfluenceMaxDedup), cmp.Or(max(cfg.PollLimit, 0), defaultConfluencePollLimit)
	maxBackoff, nowFn := max(cmp.Or(max(cfg.MaxBackoff, 0), defaultConfluenceMaxBackoff), pollInterval), cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &ConfluenceBridge{pluginID: cmp.Or(strings.TrimSpace(cfg.PluginID), DefaultConfluencePluginID), baseURL: baseURL, spaceKeys: extractStringList(cfg.SpaceKeys), cqlFilter: strings.TrimSpace(cfg.CQLFilter), includeComments: cfg.IncludeComments, pollInterval: pollInterval, maxBackoff: maxBackoff, maxDedup: maxDedup, pollLimit: pollLimit, client: client, sink: sink, publishedCommentIDs: cfg.PublishedCommentIDs, now: nowFn, seen: make(map[string]struct{}, min(maxDedup, 128))}, nil
}
func (b *ConfluenceBridge) BaseURL() string {
	if b == nil {
		return ""
	}
	return b.baseURL
}
func (b *ConfluenceBridge) SpaceKeys() []string {
	if b == nil {
		return nil
	}
	return slices.Clone(b.spaceKeys)
}
func (b *ConfluenceBridge) Stats() ConfluenceBridgeStats {
	if b == nil {
		return ConfluenceBridgeStats{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// PollOnce executes one poll cycle against vrn-plugin-confluence, sanitizes and
// deduplicates each Signal v1 envelope, and delivers new signals to the sink.
func (b *ConfluenceBridge) PollOnce(ctx context.Context) (int, error) {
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
	incComments := b.includeComments
	res, err := b.client.PollUpdates(ctx, b.pluginID, ConfluencePollUpdatesParams{SpaceKeys: slices.Clone(b.spaceKeys), Since: since, CQLFilter: b.cqlFilter, IncludeComments: &incComments, PublishedCommentIDs: publishedIDs, Limit: b.pollLimit})
	if err != nil {
		b.recordPollErr(err)
		return 0, err
	}
	delivered, firstErr := 0, error(nil)
	for _, rawSig := range res.Signals {
		if ctx.Err() != nil {
			return delivered, ctx.Err()
		}
		sig, ok := sanitizeConfluenceSignal(rawSig)
		if !ok {
			continue
		}
		dedupKey := sig.Item + "\x00" + sig.Revision
		if b.checkDuplicate(dedupKey) {
			continue
		}
		if err := b.sink.DeliverConfluenceSignal(ctx, b.baseURL, sig); err != nil {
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
func (b *ConfluenceBridge) Start(ctx context.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.running {
		lifeCtx, cancel := context.WithCancel(cmp.Or(ctx, context.Background()))
		b.running, b.lifeCtx, b.lifeCancel, b.done = true, lifeCtx, cancel, make(chan struct{})
		go b.pollLoop(lifeCtx, b.done)
	}
}
func (b *ConfluenceBridge) Stop(ctx context.Context) error {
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
func (b *ConfluenceBridge) pollLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	backoff := b.pollInterval
	for ctx.Err() == nil {
		wait := b.pollInterval
		if _, err := b.PollOnce(ctx); ctx.Err() != nil {
			return
		} else if err != nil {
			cleanErr, _ := plugins.SanitizeEgressText(err.Error())
			log.Printf("confluence bridge: poll failed: %s", cleanErr)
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
func (b *ConfluenceBridge) checkDuplicate(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.seen[key]
	if ok {
		b.stats.Duplicates++
	}
	return ok
}
func (b *ConfluenceBridge) markDelivered(key string) {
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
func (b *ConfluenceBridge) recordPollErr(err error) {
	clean, _ := plugins.SanitizeEgressText(err.Error())
	b.mu.Lock()
	b.stats.Errors++
	b.stats.LastError = clean
	b.mu.Unlock()
}
func sanitizeConfluenceSignal(raw ConfluenceSignalV1) (ConfluenceSignalV1, bool) {
	item, rev := strings.TrimSpace(raw.Item), strings.TrimSpace(raw.Revision)
	op := strings.ToLower(strings.TrimSpace(raw.Op))
	schema := cmp.Or(strings.TrimSpace(raw.Schema), "signal.v1")
	if item == "" || rev == "" || (op != "observe" && op != "withdraw") || schema != "signal.v1" {
		return ConfluenceSignalV1{}, false
	}
	clean := func(s string) string { c, _ := plugins.SanitizeEgressText(s); return c }
	return ConfluenceSignalV1{Schema: schema, Op: op, Item: clean(item), Revision: clean(rev), Replaces: clean(strings.TrimSpace(raw.Replaces)), Thread: clean(strings.TrimSpace(raw.Thread)), Title: clean(strings.TrimSpace(raw.Title)), Text: clean(raw.Text), Author: ConfluenceSignalAuthor{Label: clean(strings.TrimSpace(raw.Author.Label)), Kind: clean(strings.TrimSpace(raw.Author.Kind))}, Path: clean(strings.TrimSpace(raw.Path))}, true
}
func normalizeConfluenceBaseURL(raw string) (string, string, error) {
	base := strings.TrimSpace(raw)
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(base, "?#%\\") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return "", "", errors.New("confluence bridge: valid https base_url without credentials or query parameters is required")
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	return u.String(), u.Hostname(), nil
}
func (rt *Runtime) SetConfluenceSignalSink(sink ConfluenceSignalSink) {
	rt.updateConfluenceState(func() { rt.cf.sink = sink })
}
func (rt *Runtime) SetConfluenceClientFactory(factory ConfluenceClientFactory) {
	rt.updateConfluenceState(func() { rt.cf.clientFactory = factory })
}
func (rt *Runtime) SetConfluencePollTiming(pollInterval, maxBackoff time.Duration) {
	rt.updateConfluenceState(func() { rt.cf.pollInterval, rt.cf.maxBackoff = pollInterval, maxBackoff })
}
func (rt *Runtime) SetConfluencePublishedCommentIDs(fn func(context.Context) []string) {
	rt.updateConfluenceState(func() { rt.cf.publishedCommentIDs = fn })
}
func (rt *Runtime) updateConfluenceState(fn func()) {
	if rt != nil {
		rt.mu.Lock()
		fn()
		rt.mu.Unlock()
		rt.reconcileConfluenceBridge()
	}
}
func (rt *Runtime) ConfluenceBridge() *ConfluenceBridge {
	if rt == nil {
		return nil
	}
	rt.cf.mu.Lock()
	defer rt.cf.mu.Unlock()
	return rt.cf.bridge
}
func (rt *Runtime) reconcileConfluenceIfMatch(id string) {
	if id == DefaultConfluencePluginID {
		rt.reconcileConfluenceBridge()
	}
}
func (rt *Runtime) stopConfluenceBridge(ctx context.Context) error {
	rt.cf.mu.Lock()
	defer rt.cf.mu.Unlock()
	bridge, cleanup := rt.cf.bridge, rt.cf.cleanup
	rt.cf.bridge, rt.cf.cleanup = nil, nil
	var err error
	if bridge != nil {
		err = bridge.Stop(ctx)
	}
	if cleanup != nil {
		err = cmp.Or(err, cleanup(ctx))
	}
	return err
}
func (rt *Runtime) reconcileConfluenceBridge() {
	if rt == nil {
		return
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = rt.stopConfluenceBridge(stopCtx)
	cancel()
	rt.cf.mu.Lock()
	defer rt.cf.mu.Unlock()
	rt.mu.Lock()
	closed, sink, factory, pubIDs := rt.closed, rt.cf.sink, rt.cf.clientFactory, rt.cf.publishedCommentIDs
	disc, secretBox, projectID, scratchRoot := rt.discovered[DefaultConfluencePluginID], rt.secretBox, rt.projectID, rt.scratchRoot
	pollInt, maxBack := rt.cf.pollInterval, rt.cf.maxBackoff
	rawCfg, secretsCopy := map[string]any(nil), map[string]persistedPluginSecret(nil)
	if cur := rt.state[DefaultConfluencePluginID]; cur != nil {
		rawCfg, secretsCopy = maps.Clone(cur.Config), maps.Clone(cur.Secrets)
	}
	rt.mu.Unlock()
	st, ok := plugins.PluginStatus{}, false
	if !closed && sink != nil && rt.reg != nil {
		st, ok = rt.reg.Get(DefaultConfluencePluginID)
	}
	if !ok || !st.Enabled {
		return
	}
	secList, secErr := rt.reg.ListSecretStatus(DefaultConfluencePluginID)
	hasSecret := secErr == nil && (len(secList) == 0 || slices.ContainsFunc(secList, func(s plugins.SecretStatus) bool { return s.Configured }))
	cfg, cfgOK := buildConfluenceBridgeConfig(rawCfg, pollInt, maxBack, pubIDs)
	if !hasSecret || !cfgOK {
		return
	}
	client, cleanup, err := rt.makeConfluenceClient(factory, disc, st, rawCfg, cfg, secretBox, projectID, scratchRoot, secretsCopy)
	bridge, bErr := (*ConfluenceBridge)(nil), error(nil)
	if err == nil && client != nil {
		bridge, bErr = NewConfluenceBridge(client, sink, cfg)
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
	rt.cf.bridge, rt.cf.cleanup = bridge, cleanup
}
func (rt *Runtime) makeConfluenceClient(factory ConfluenceClientFactory, disc plugins.DiscoveredPlugin, st plugins.PluginStatus, rawCfg map[string]any, cfg ConfluenceBridgeConfig, secretBox *plugins.SecretBox, projectID, scratchRoot string, persisted map[string]persistedPluginSecret) (ConfluencePluginClient, func(context.Context) error, error) {
	if factory != nil {
		return factory(rt.reg, cfg)
	}
	if !disc.Executable || disc.BinaryPath == "" || st.BinarySHA256 == "" {
		return nil, nil, nil
	}
	rpc := &liveConfluenceRPC{
		disc: disc, expectedSHA: st.BinarySHA256, scratchRoot: scratchRoot, config: filterNonSecretConfig(rawCfg, disc.Manifest),
		openSecrets: func() (map[string]string, error) {
			return openPersistedConfluenceSecrets(secretBox, projectID, persisted)
		},
	}
	return NewRegistryConfluenceClient(rpc), rpc.Close, nil
}
func openPersistedConfluenceSecrets(secretBox *plugins.SecretBox, projectID string, persisted map[string]persistedPluginSecret) (map[string]string, error) {
	if len(persisted) == 0 {
		return map[string]string{}, nil
	}
	if secretBox == nil {
		return nil, plugins.ErrSecretBoxUnavailable
	}
	out := make(map[string]string, len(persisted))
	for key, sec := range persisted {
		plain, err := secretBox.OpenSecret(projectID, DefaultConfluencePluginID, key, security.EncryptedSecret{KeyID: sec.KeyID, Nonce: sec.Nonce, Ciphertext: sec.Ciphertext})
		if err != nil {
			clear(out)
			return nil, err
		}
		out[key] = plain
	}
	return out, nil
}
func buildConfluenceBridgeConfig(cfg map[string]any, pollInterval, maxBackoff time.Duration, pubIDs func(context.Context) []string) (ConfluenceBridgeConfig, bool) {
	if enabled, ok := cfg["poll_enabled"].(bool); ok && !enabled {
		return ConfluenceBridgeConfig{}, false
	}
	rawBase, _ := cfg["base_url"].(string)
	baseURL, _, err := normalizeConfluenceBaseURL(rawBase)
	if err != nil {
		return ConfluenceBridgeConfig{}, false
	}
	if pollInterval <= 0 {
		switch v := cfg["poll_interval_seconds"].(type) {
		case float64:
			pollInterval = time.Duration(max(v, 0)) * time.Second
		case int:
			pollInterval = time.Duration(max(v, 0)) * time.Second
		case int64:
			pollInterval = time.Duration(max(v, 0)) * time.Second
		case json.Number:
			n, _ := v.Int64()
			pollInterval = time.Duration(max(n, 0)) * time.Second
		}
	}
	includeComments := true
	if v, ok := cfg["include_comments"].(bool); ok {
		includeComments = v
	}
	spaces := extractStringList(cfg["space_keys"])
	if s, ok := cfg["space_keys"].(string); ok {
		spaces = extractStringList(strings.Split(s, ","))
	}
	cqlFilter, _ := cfg["cql_filter"].(string)
	return ConfluenceBridgeConfig{PluginID: DefaultConfluencePluginID, BaseURL: baseURL, SpaceKeys: spaces, CQLFilter: strings.TrimSpace(cqlFilter), IncludeComments: includeComments, PollInterval: pollInterval, MaxBackoff: maxBackoff, PublishedCommentIDs: pubIDs}, true
}
func buildConfluenceSandboxSpec(disc plugins.DiscoveredPlugin, scratchDir string, cfg map[string]any) *plugins.SandboxSpec {
	if disc.Manifest == nil {
		return nil
	}
	allowed := slices.Clone(disc.Manifest.Permissions.Network)
	if rawBase, _ := cfg["base_url"].(string); rawBase != "" {
		if _, host, err := normalizeConfluenceBaseURL(rawBase); err == nil && host != "" && !slices.Contains(allowed, host) {
			allowed = append(allowed, host)
		}
	}
	return &plugins.SandboxSpec{PluginDir: filepath.Dir(disc.BinaryPath), ScratchDir: scratchDir, NetworkMode: map[bool]string{true: "allowlist_https", false: "none"}[len(allowed) > 0], AllowedHosts: allowed}
}
func (r *liveConfluenceRPC) Call(ctx context.Context, method string, params, out any) error {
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
func (r *liveConfluenceRPC) spawnLocked(ctx context.Context) (*plugins.Client, error) {
	secrets, err := r.openSecrets()
	if err != nil {
		return nil, err
	}
	defer clear(secrets)
	if r.scratchRoot != "" {
		_ = os.MkdirAll(r.scratchRoot, 0o700)
	}
	scratchDir, err := os.MkdirTemp(r.scratchRoot, "cf-bridge-*")
	if err != nil {
		return nil, err
	}
	proc, err := plugins.SpawnProcess(context.Background(), plugins.SpawnConfig{PluginID: DefaultConfluencePluginID, BinaryPath: r.disc.BinaryPath, ScratchDir: scratchDir, ExpectedSHA256: r.expectedSHA, RequirePin: true, Sandbox: buildConfluenceSandboxSpec(r.disc, scratchDir, r.config), Secrets: secrets})
	if err != nil {
		_ = os.RemoveAll(scratchDir)
		return nil, err
	}
	client := plugins.NewProcessClient(proc)
	initCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), 15*time.Second)
	_, err = client.Initialize(initCtx, pluginapi.InitializeParams{ProtocolVersion: pluginapi.ProtocolVersion, PluginID: DefaultConfluencePluginID, Config: r.config, TempDir: scratchDir, HostInfo: &pluginapi.HostInfo{Name: "vernier", Version: "1"}})
	cancel()
	if err != nil {
		_ = client.Close()
		_ = os.RemoveAll(scratchDir)
		return nil, err
	}
	r.client, r.scratchDir = client, scratchDir
	return client, nil
}
func (r *liveConfluenceRPC) resetLocked() {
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
func (r *liveConfluenceRPC) Close(_ context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.resetLocked()
	return nil
}
