package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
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
	CapabilitySensorPoll    pluginapi.Capability = "sensor.poll"
	CapabilitySourcesSearch pluginapi.Capability = "sources.search"
	CapabilityToolsExec     pluginapi.Capability = "tools.exec"
	MethodSensorPoll                             = "sensor/poll"
)

var (
	ErrSourceManagerClosed  = errors.New("source signal manager: closed")
	ErrSourceToolsACLDenied = errors.New("source signal manager: tools acl denied")
)

type (
	SourceSignalAuthor struct {
		Label string `json:"label"`
		Kind  string `json:"kind,omitempty"`
	}
	SourceSignalV1 struct {
		Schema   string             `json:"schema"`
		Op       string             `json:"op"`
		Item     string             `json:"item"`
		Revision string             `json:"revision"`
		Replaces string             `json:"replaces"`
		Thread   string             `json:"thread,omitempty"`
		Title    string             `json:"title,omitempty"`
		Text     string             `json:"text,omitempty"`
		Author   SourceSignalAuthor `json:"author,omitzero"`
		Path     string             `json:"path,omitempty"`
	}
	SourceSignalDelivery struct {
		PluginID   string         `json:"plugin_id"`
		Scope      string         `json:"scope,omitempty"`
		OriginHost string         `json:"origin_host,omitempty"`
		Signal     SourceSignalV1 `json:"signal"`
	}
	SourcePollParams struct {
		Cursor     string         `json:"cursor,omitempty"`
		Since      string         `json:"since,omitempty"`
		Limit      int            `json:"limit,omitempty"`
		ExcludeIDs []string       `json:"exclude_ids,omitempty"`
		Config     map[string]any `json:"config,omitempty"`
	}
	SourcePollResult struct {
		Signals    []SourceSignalV1 `json:"signals"`
		NextCursor string           `json:"next_cursor,omitempty"`
		NextSince  string           `json:"next_since,omitempty"`
		Scope      string           `json:"scope,omitempty"`
		OriginHost string           `json:"origin_host,omitempty"`
	}
	SourcePluginCapabilities struct {
		SensorPoll    bool `json:"sensor_poll"`
		SourcesSearch bool `json:"sources_search"`
		SourceProvide bool `json:"source_provide"`
		ToolsExec     bool `json:"tools_exec"`
		ToolsProvide  bool `json:"tools_provide"`
	}
	ManagedSourcePlugin struct {
		PluginID     string                   `json:"plugin_id"`
		Capabilities SourcePluginCapabilities `json:"capabilities"`
		OriginHost   string                   `json:"origin_host,omitempty"`
		Scope        string                   `json:"scope,omitempty"`
		Config       map[string]any           `json:"config,omitempty"`
		PollActive   bool                     `json:"poll_active"`
	}
	SourcePollerStats struct {
		Polls, Delivered, Duplicates, Errors int64
		LastError, Cursor, Since             string
	}
	SourceSignalSink interface {
		DeliverSourceSignal(context.Context, SourceSignalDelivery) error
	}
	SourceSignalSinkFunc func(context.Context, SourceSignalDelivery) error
	SourcePollClient     interface {
		PollSignals(context.Context, string, SourcePollParams) (SourcePollResult, error)
	}
	sourcePollClientFunc             func(context.Context, string, SourcePollParams) (SourcePollResult, error)
	SourcePollClientFactory          func(*plugins.Registry, ManagedSourcePlugin) (SourcePollClient, func(context.Context) error, error)
	SourceSignalBridgeManagerOptions struct {
		Runtime                  *Runtime
		Registry                 *plugins.Registry
		ToolsBridge              *plugins.ToolsBridge
		Sink                     SourceSignalSink
		ClientFactory            SourcePollClientFactory
		Discovered               func(string) (plugins.DiscoveredPlugin, bool)
		ConfigFor                func(string) map[string]any
		ExcludeIDs               func(context.Context, string) []string
		PollInterval, MaxBackoff time.Duration
		MaxDedup, PollLimit      int
	}
	SourceSignalPoller struct {
		plugin     ManagedSourcePlugin
		opts       SourceSignalBridgeManagerOptions
		client     SourcePollClient
		cleanup    func(context.Context) error
		mu         sync.Mutex
		seen       map[string]struct{}
		seenOrder  []string
		stats      SourcePollerStats
		lifeCancel context.CancelFunc
		done       chan struct{}
	}
	// SourceSignalBridgeManager supervises enabled source/signal/tool plugins discovered via manifest.json.
	SourceSignalBridgeManager struct {
		opts        SourceSignalBridgeManagerOptions
		reconcileMu sync.Mutex
		mu          sync.RWMutex
		managed     map[string]ManagedSourcePlugin
		pollers     map[string]*SourceSignalPoller
		closed      bool
	}
)

func (f SourceSignalSinkFunc) DeliverSourceSignal(ctx context.Context, d SourceSignalDelivery) error {
	return f(ctx, d)
}
func (f sourcePollClientFunc) PollSignals(ctx context.Context, id string, p SourcePollParams) (SourcePollResult, error) {
	return f(ctx, id, p)
}
func (c SourcePluginCapabilities) Any() bool {
	return c.SensorPoll || c.SourcesSearch || c.SourceProvide || c.ToolsExec || c.ToolsProvide
}
func ClassifySourceCapabilities(caps []pluginapi.Capability) SourcePluginCapabilities {
	return SourcePluginCapabilities{SensorPoll: slices.Contains(caps, CapabilitySensorPoll), SourcesSearch: slices.Contains(caps, CapabilitySourcesSearch), SourceProvide: slices.Contains(caps, pluginapi.CapabilitySourceProvide), ToolsExec: slices.Contains(caps, CapabilityToolsExec), ToolsProvide: slices.Contains(caps, pluginapi.CapabilityToolsProvide)}
}
func NewRegistrySourcePollClient(rpc interface {
	Call(context.Context, string, any, any) error
}) SourcePollClient {
	return sourcePollClientFunc(func(ctx context.Context, id string, p SourcePollParams) (SourcePollResult, error) {
		var res SourcePollResult
		if rpc == nil {
			return res, fmt.Errorf("source signal poller: RPC invoker unavailable for %s", strings.TrimSpace(id))
		}
		return res, rpc.Call(ctx, MethodSensorPoll, p, &res)
	})
}
func NewSourceSignalPoller(client SourcePollClient, sink SourceSignalSink, plugin ManagedSourcePlugin, opts SourceSignalBridgeManagerOptions) (*SourceSignalPoller, error) {
	id := strings.TrimSpace(plugin.PluginID)
	if client == nil || sink == nil || !isSafePluginSegment(id) {
		return nil, errors.New("source signal poller: valid plugin_id, client, and sink are required")
	}
	opts.Sink, opts.PollInterval = sink, cmp.Or(max(resolvePollInterval(opts.PollInterval, plugin.Config), 0), 60*time.Second)
	opts.MaxBackoff, opts.MaxDedup, opts.PollLimit = max(cmp.Or(max(opts.MaxBackoff, 0), 5*time.Minute), opts.PollInterval), cmp.Or(max(opts.MaxDedup, 0), 2048), cmp.Or(max(opts.PollLimit, 0), 100)
	plugin.PluginID, plugin.Scope, plugin.OriginHost, plugin.Config = id, strings.TrimSpace(plugin.Scope), NormalizeOriginHost(plugin.OriginHost), maps.Clone(plugin.Config)
	return &SourceSignalPoller{plugin: plugin, opts: opts, client: client, seen: make(map[string]struct{}, min(opts.MaxDedup, 128))}, nil
}
func (p *SourceSignalPoller) Stats() SourcePollerStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}
func (p *SourceSignalPoller) PollOnce(ctx context.Context) (int, error) {
	ctx = cmp.Or(ctx, context.Background())
	p.mu.Lock()
	params := SourcePollParams{Cursor: p.stats.Cursor, Since: p.stats.Since, Limit: p.opts.PollLimit, Config: maps.Clone(p.plugin.Config)}
	p.stats.Polls++
	p.mu.Unlock()
	if p.opts.ExcludeIDs != nil {
		params.ExcludeIDs = p.opts.ExcludeIDs(ctx, p.plugin.PluginID)
	}
	res, err := p.client.PollSignals(ctx, p.plugin.PluginID, params)
	if err != nil {
		return 0, p.recordErr(err)
	}
	scope, host, delivered, firstErr := cmp.Or(strings.TrimSpace(res.Scope), p.plugin.Scope), cmp.Or(NormalizeOriginHost(res.OriginHost), p.plugin.OriginHost), 0, error(nil)
	for _, raw := range res.Signals {
		if ctx.Err() != nil {
			return delivered, ctx.Err()
		}
		sig, ok := sanitizeSourceSignal(raw)
		key := sig.Item + "\x00" + sig.Revision
		p.mu.Lock()
		_, dup := p.seen[key]
		if ok && dup {
			p.stats.Duplicates++
		}
		p.mu.Unlock()
		if !ok || dup {
			continue
		}
		if err := p.opts.Sink.DeliverSourceSignal(ctx, SourceSignalDelivery{PluginID: p.plugin.PluginID, Scope: scope, OriginHost: host, Signal: sig}); err != nil {
			firstErr = cmp.Or(firstErr, p.recordErr(err))
			continue
		}
		p.mu.Lock()
		if len(p.seenOrder) >= p.opts.MaxDedup {
			delete(p.seen, p.seenOrder[0])
			p.seenOrder = p.seenOrder[1:]
		}
		p.seen[key], p.seenOrder, p.stats.Delivered = struct{}{}, append(p.seenOrder, key), p.stats.Delivered+1
		p.mu.Unlock()
		delivered++
	}
	if firstErr == nil {
		p.mu.Lock()
		p.stats.Cursor, p.stats.Since, p.stats.LastError = cmp.Or(strings.TrimSpace(res.NextCursor), p.stats.Cursor), cmp.Or(strings.TrimSpace(res.NextSince), p.stats.Since), ""
		p.mu.Unlock()
	}
	return delivered, firstErr
}
func (p *SourceSignalPoller) recordErr(err error) error {
	clean, _ := plugins.SanitizeEgressText(err.Error())
	p.mu.Lock()
	p.stats.Errors, p.stats.LastError = p.stats.Errors+1, clean
	p.mu.Unlock()
	return err
}
func (p *SourceSignalPoller) Start(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done != nil {
		return
	}
	lifeCtx, cancel := context.WithCancel(cmp.Or(ctx, context.Background()))
	done := make(chan struct{})
	p.lifeCancel, p.done = cancel, done
	go func() {
		defer close(done)
		for backoff := p.opts.PollInterval; lifeCtx.Err() == nil; {
			wait, nextBackoff := p.opts.PollInterval, p.opts.PollInterval
			if _, err := p.PollOnce(lifeCtx); err != nil && lifeCtx.Err() == nil {
				slog.Warn(fmt.Sprintf("source signal poller [%s]: poll failed: %s", p.plugin.PluginID, p.Stats().LastError))
				wait, nextBackoff = backoff, min(backoff*2, p.opts.MaxBackoff)
			}
			backoff = nextBackoff
			select {
			case <-lifeCtx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
}
func (p *SourceSignalPoller) Stop(ctx context.Context) error {
	p.mu.Lock()
	cancel, done, cleanup := p.lifeCancel, p.done, p.cleanup
	p.lifeCancel, p.done, p.cleanup = nil, nil, nil
	p.mu.Unlock()
	if done != nil {
		cancel()
		<-done
	}
	if cleanup != nil {
		return cleanup(ctx)
	}
	return nil
}
func sanitizeSourceSignal(raw SourceSignalV1) (SourceSignalV1, bool) {
	item, rev, op, schema := strings.TrimSpace(raw.Item), strings.TrimSpace(raw.Revision), strings.ToLower(strings.TrimSpace(raw.Op)), cmp.Or(strings.TrimSpace(raw.Schema), "signal.v1")
	if item == "" || rev == "" || (op != "observe" && op != "withdraw") || schema != "signal.v1" {
		return SourceSignalV1{}, false
	}
	c := func(s string) string { out, _ := plugins.SanitizeEgressText(s); return out }
	return SourceSignalV1{Schema: schema, Op: op, Item: c(item), Revision: c(rev), Replaces: c(strings.TrimSpace(raw.Replaces)), Thread: c(strings.TrimSpace(raw.Thread)), Title: c(strings.TrimSpace(raw.Title)), Text: c(raw.Text), Author: SourceSignalAuthor{Label: c(strings.TrimSpace(raw.Author.Label)), Kind: c(strings.TrimSpace(raw.Author.Kind))}, Path: c(strings.TrimSpace(raw.Path))}, true
}
func NewSourceSignalBridgeManager(opts SourceSignalBridgeManagerOptions) (*SourceSignalBridgeManager, error) {
	var err error
	if opts.Runtime != nil {
		opts.Registry = cmp.Or(opts.Registry, opts.Runtime.reg)
	}
	if opts.Registry == nil {
		return nil, errors.New("source signal manager: registry is required")
	}
	if opts.ToolsBridge == nil && opts.Runtime != nil && opts.Runtime.reg == opts.Registry {
		opts.ToolsBridge, err = opts.Runtime.ToolsBridge()
	} else if opts.ToolsBridge == nil {
		opts.ToolsBridge, err = plugins.NewToolsBridge(opts.Registry)
	}
	if err != nil {
		return nil, err
	}
	return &SourceSignalBridgeManager{opts: opts, managed: map[string]ManagedSourcePlugin{}, pollers: map[string]*SourceSignalPoller{}}, nil
}
func (rt *Runtime) PluginOriginHost(pluginID string) string {
	if id := strings.TrimSpace(pluginID); rt != nil && id != "" {
		rt.mu.Lock()
		disc, cur := rt.discovered[id], rt.state[id]
		rt.mu.Unlock()
		if cur != nil {
			return ResolveManifestOriginHost(disc.Manifest, cur.Config)
		}
		return ResolveManifestOriginHost(disc.Manifest, nil)
	}
	return ""
}
func (m *SourceSignalBridgeManager) ReconcileAll(ctx context.Context) error {
	return m.reconcile(ctx, "")
}
func (m *SourceSignalBridgeManager) ReconcilePlugin(ctx context.Context, id string) error {
	return m.reconcile(ctx, strings.TrimSpace(id))
}
func (m *SourceSignalBridgeManager) Poller(id string) *SourceSignalPoller {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.pollers[strings.TrimSpace(id)]
}
func (m *SourceSignalBridgeManager) reconcile(ctx context.Context, onlyID string) error {
	if m == nil {
		return nil
	}
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	if m.closed {
		return ErrSourceManagerClosed
	}
	ctx = cmp.Or(ctx, context.Background())
	if onlyID != "" {
		st, ok := m.opts.Registry.Get(onlyID)
		return m.reconcileOne(ctx, onlyID, st, ok)
	}
	present, firstErr := map[string]bool{}, error(nil)
	for _, st := range m.opts.Registry.List() {
		present[st.ID] = true
		firstErr = cmp.Or(firstErr, m.reconcileOne(ctx, st.ID, st, true))
	}
	for _, id := range slices.Collect(maps.Keys(m.managed)) {
		if !present[id] {
			firstErr = cmp.Or(firstErr, m.reconcileOne(ctx, id, plugins.PluginStatus{}, false))
		}
	}
	return firstErr
}
func (m *SourceSignalBridgeManager) reconcileOne(ctx context.Context, id string, st plugins.PluginStatus, found bool) error {
	m.mu.Lock()
	old := m.pollers[id]
	delete(m.pollers, id)
	m.mu.Unlock()
	var stopErr, startErr error
	if old != nil {
		stopErr = old.Stop(ctx)
	}
	disc, cfg := plugins.DiscoveredPlugin{}, map[string]any(nil)
	if m.opts.Runtime != nil {
		m.opts.Runtime.mu.Lock()
		disc = m.opts.Runtime.discovered[id]
		if cur := m.opts.Runtime.state[id]; cur != nil {
			cfg = maps.Clone(cur.Config)
		}
		m.opts.Runtime.mu.Unlock()
	}
	if m.opts.Discovered != nil {
		disc, _ = m.opts.Discovered(id)
	}
	if m.opts.ConfigFor != nil {
		cfg = maps.Clone(m.opts.ConfigFor(id))
	}
	cfg, caps := filterNonSecretConfig(cfg, disc.Manifest), ClassifySourceCapabilities(st.Capabilities)
	if disc.Manifest != nil && len(disc.Manifest.Capabilities) > 0 {
		caps = ClassifySourceCapabilities(disc.Manifest.Capabilities)
	}
	if !found || !st.Enabled || !st.Trusted || st.State == plugins.PluginStatePausedDrift || !caps.Any() {
		m.mu.Lock()
		delete(m.managed, id)
		m.mu.Unlock()
		return stopErr
	}
	entry, poller := ManagedSourcePlugin{PluginID: id, Capabilities: caps, OriginHost: ResolveManifestOriginHost(disc.Manifest, cfg), Scope: extractScope(cfg), Config: cfg}, (*SourceSignalPoller)(nil)
	if caps.SensorPoll {
		poller, startErr = m.startPoller(ctx, entry, disc, st)
		entry.PollActive = startErr == nil && poller != nil
	}
	m.mu.Lock()
	if poller != nil {
		m.pollers[id] = poller
	}
	m.managed[id] = entry
	m.mu.Unlock()
	return cmp.Or(stopErr, startErr)
}
func (m *SourceSignalBridgeManager) startPoller(ctx context.Context, entry ManagedSourcePlugin, disc plugins.DiscoveredPlugin, st plugins.PluginStatus) (poller *SourceSignalPoller, err error) {
	if enabled, ok := entry.Config["poll_enabled"].(bool); ok && !enabled {
		return nil, nil
	}
	secList, err := m.opts.Registry.ListSecretStatus(entry.PluginID)
	if m.opts.Sink == nil || err != nil ||
		(disc.Manifest == nil && slices.ContainsFunc(secList, func(s plugins.SecretStatus) bool { return !s.Configured })) ||
		(disc.Manifest != nil && slices.ContainsFunc(disc.Manifest.ConfigSchema.Fields, func(f pluginapi.ConfigField) bool {
			return f.Secret && f.Required && !slices.ContainsFunc(secList, func(s plugins.SecretStatus) bool { return s.Key == f.Name && s.Configured })
		})) {
		return nil, nil
	}
	client, cleanup := SourcePollClient(nil), (func(context.Context) error)(nil)
	if m.opts.ClientFactory != nil {
		client, cleanup, err = m.opts.ClientFactory(m.opts.Registry, entry)
	} else if disc.Executable && disc.BinaryPath != "" && st.BinarySHA256 != "" {
		cfg := maps.Clone(entry.Config)
		client = sourcePollClientFunc(func(callCtx context.Context, id string, p SourcePollParams) (SourcePollResult, error) {
			return pollLivePlugin(callCtx, m.opts.Runtime, id, st.BinarySHA256, disc, cfg, p)
		})
	}
	if err == nil && client != nil {
		if poller, err = NewSourceSignalPoller(client, m.opts.Sink, entry, m.opts); err == nil {
			poller.cleanup = cleanup
			poller.Start(context.Background())
			return poller, nil
		}
	}
	if cleanup != nil {
		_ = cleanup(ctx)
	}
	return nil, err
}
func (m *SourceSignalBridgeManager) Close(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	m.mu.Lock()
	active := m.pollers
	m.closed, m.managed, m.pollers = true, map[string]ManagedSourcePlugin{}, map[string]*SourceSignalPoller{}
	m.mu.Unlock()
	var firstErr error
	for _, p := range active {
		firstErr = cmp.Or(firstErr, p.Stop(cmp.Or(ctx, context.Background())))
	}
	return firstErr
}
func (m *SourceSignalBridgeManager) ManagedPlugins() []ManagedSourcePlugin {
	m.mu.RLock()
	out := slices.Collect(maps.Values(m.managed))
	m.mu.RUnlock()
	for i := range out {
		out[i].Config = maps.Clone(out[i].Config)
	}
	slices.SortFunc(out, func(a, b ManagedSourcePlugin) int { return cmp.Compare(a.PluginID, b.PluginID) })
	return out
}
func (m *SourceSignalBridgeManager) ManagedPlugin(id string) (ManagedSourcePlugin, bool) {
	m.mu.RLock()
	p, ok := m.managed[strings.TrimSpace(id)]
	m.mu.RUnlock()
	p.Config = maps.Clone(p.Config)
	return p, ok
}
func (m *SourceSignalBridgeManager) CheckToolsACL(pluginID, action, callerRole string) error {
	if m == nil || m.opts.Registry == nil {
		return fmt.Errorf("%w: manager unavailable", ErrSourceToolsACLDenied)
	}
	id, role := strings.TrimSpace(pluginID), cmp.Or(strings.ToLower(strings.TrimSpace(callerRole)), plugins.CallerRoleAgent)
	m.mu.RLock()
	closed := m.closed
	entry, managed := m.managed[id]
	m.mu.RUnlock()
	if closed {
		return ErrSourceManagerClosed
	}
	st, ok := m.opts.Registry.Get(id)
	if (role != plugins.CallerRoleAgent && role != plugins.CallerRoleOperator) || !ok || !st.Enabled || !st.Trusted || st.State == plugins.PluginStatePausedDrift || !managed ||
		!map[string]bool{"tools.list": entry.Capabilities.ToolsExec || entry.Capabilities.ToolsProvide, "tools.exec": entry.Capabilities.ToolsExec || entry.Capabilities.ToolsProvide, "tools.call": entry.Capabilities.ToolsExec || entry.Capabilities.ToolsProvide, "sources.list": entry.Capabilities.SourceProvide, "sources.fetch": entry.Capabilities.SourceProvide, "sources.search": entry.Capabilities.SourcesSearch || entry.Capabilities.SourceProvide}[strings.ToLower(strings.TrimSpace(action))] {
		return fmt.Errorf("%w: plugin %q action %q role %q denied", ErrSourceToolsACLDenied, id, action, role)
	}
	return nil
}
func (m *SourceSignalBridgeManager) ListTools(ctx context.Context, id string) ([]pluginapi.PluginToolSpec, string, error) {
	if err := m.CheckToolsACL(id, "tools.list", plugins.CallerRoleOperator); err != nil {
		return nil, "", err
	}
	return m.opts.ToolsBridge.ListTools(ctx, id)
}
func (m *SourceSignalBridgeManager) CallTool(ctx context.Context, id string, p pluginapi.ToolCallParams) (plugins.ToolCallOutcome, error) {
	if err := m.CheckToolsACL(id, "tools.exec", p.CallerRole); err != nil {
		return plugins.ToolCallOutcome{}, err
	}
	return m.opts.ToolsBridge.CallTool(ctx, id, p)
}
func (m *SourceSignalBridgeManager) ListSources(ctx context.Context, id string, p pluginapi.SourceListParams) (plugins.SourceListOutcome, error) {
	if err := m.CheckToolsACL(id, "sources.list", plugins.CallerRoleAgent); err != nil {
		return plugins.SourceListOutcome{}, err
	}
	return m.opts.ToolsBridge.ListSources(ctx, id, p)
}
func (m *SourceSignalBridgeManager) FetchSource(ctx context.Context, id string, p pluginapi.SourceFetchParams) (plugins.SourceFetchOutcome, error) {
	if err := m.CheckToolsACL(id, "sources.fetch", plugins.CallerRoleAgent); err != nil {
		return plugins.SourceFetchOutcome{}, err
	}
	return m.opts.ToolsBridge.FetchSource(ctx, id, p)
}
func ResolveManifestOriginHost(manifest *pluginapi.Manifest, cfg map[string]any) string {
	normAny := func(v any) string { s, _ := v.(string); return NormalizeOriginHost(s) }
	if h := cmp.Or(normAny(cfg["base_url"]), normAny(cfg["origin_host"])); h != "" || manifest == nil {
		return h
	}
	for _, f := range manifest.ConfigSchema.Fields {
		if (f.Name == "base_url" || f.Name == "origin_host") && !f.Secret && normAny(f.Default) != "" {
			return normAny(f.Default)
		}
	}
	for _, h := range manifest.Permissions.Network {
		if host := NormalizeOriginHost(h); host != "" {
			return host
		}
	}
	return ""
}
func NormalizeOriginHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n\x00\\") || (!strings.Contains(s, "://") && strings.ContainsAny(s, "/?#")) {
		return ""
	}
	u, err := url.Parse(map[bool]string{true: s, false: "https://" + s}[strings.Contains(s, "://")])
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || strings.HasSuffix(u.Host, ":") {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host != "" && u.Port() != "" && u.Port() != "443" && u.Port() != "80" {
		return net.JoinHostPort(host, u.Port())
	}
	return host
}
func extractScope(cfg map[string]any) string {
	for _, k := range []string{"scope", "workspace", "space", "project", "repository", "channel", "board"} {
		if s, ok := cfg[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}
func resolvePollInterval(override time.Duration, cfg map[string]any) time.Duration {
	if override > 0 {
		return override
	}
	if d, _ := time.ParseDuration(strings.TrimSpace(fmt.Sprint(cfg["poll_interval"]))); d > 0 {
		return d
	}
	switch v := cfg["poll_interval_seconds"].(type) {
	case float64:
		return time.Duration(max(v, 0)) * time.Second
	case int:
		return time.Duration(max(v, 0)) * time.Second
	}
	return 0
}
func pollLivePlugin(ctx context.Context, rt *Runtime, id, expectedSHA string, disc plugins.DiscoveredPlugin, cfg map[string]any, p SourcePollParams) (res SourcePollResult, err error) {
	secrets, root := map[string]string{}, ""
	if rt != nil {
		root = strings.TrimSpace(rt.scratchRoot)
		rt.mu.Lock()
		if cur := rt.state[id]; cur != nil && len(cur.Secrets) > 0 && rt.secretBox == nil {
			err = plugins.ErrSecretBoxUnavailable
		} else if cur != nil {
			for k, s := range cur.Secrets {
				if secrets[k], err = rt.secretBox.OpenSecret(rt.projectID, id, k, security.EncryptedSecret{KeyID: s.KeyID, Nonce: s.Nonce, Ciphertext: s.Ciphertext}); err != nil {
					break
				}
			}
		}
		rt.mu.Unlock()
	}
	defer clear(secrets)
	if err != nil {
		return res, err
	}
	_ = os.MkdirAll(root, 0o700)
	dir, err := os.MkdirTemp(root, "source-poll-*")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(dir)
	var sb *plugins.SandboxSpec
	if disc.Manifest != nil {
		sb = &plugins.SandboxSpec{PluginDir: filepath.Dir(disc.BinaryPath), ScratchDir: dir, NetworkMode: map[bool]string{true: "allowlist", false: "none"}[len(disc.Manifest.Permissions.Network) > 0], AllowedHosts: slices.Clone(disc.Manifest.Permissions.Network)}
	}
	proc, err := plugins.SpawnProcess(ctx, plugins.SpawnConfig{PluginID: id, BinaryPath: disc.BinaryPath, ScratchDir: dir, ExpectedSHA256: expectedSHA, RequirePin: true, Sandbox: sb, Secrets: secrets})
	if err != nil {
		return res, err
	}
	client := plugins.NewProcessClient(proc)
	defer func() { _ = client.Close() }()
	if _, err = client.Initialize(ctx, pluginapi.InitializeParams{ProtocolVersion: pluginapi.ProtocolVersion, PluginID: id, Config: cfg, TempDir: dir, HostInfo: &pluginapi.HostInfo{Name: "vernier", Version: "1"}}); err == nil {
		err = client.Call(ctx, MethodSensorPoll, p, &res)
	}
	return res, err
}
