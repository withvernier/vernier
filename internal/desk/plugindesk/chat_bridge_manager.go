package plugindesk

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const chatBridgeStopTimeout = 2 * time.Second

type (
	// ChatPluginDescriptor describes one plugin candidate inspected by ChatBridgeManager.
	ChatPluginDescriptor struct {
		PluginID, ConfigDigest string
		Status                 plugins.PluginStatus
		Discovered             plugins.DiscoveredPlugin
		Config                 map[string]any
		OpenSecrets            func() (map[string]string, error)
	}
	// ChatPluginSource supplies registered plugin descriptors and secret statuses to ChatBridgeManager.
	ChatPluginSource interface {
		ListChatPlugins() []ChatPluginDescriptor
		GetChatPlugin(pluginID string) (ChatPluginDescriptor, bool)
		ListSecretStatus(pluginID string) ([]plugins.SecretStatus, error)
	}
	// ChatClientFactory creates a ChatPluginClient and optional cleanup hook for a plugin bridge.
	ChatClientFactory func(reg *plugins.Registry, desc ChatPluginDescriptor, cfg ChatBridgeConfig) (ChatPluginClient, func(context.Context) error, error)
	// ChatBridgeManagerConfig configures a dynamic multi-plugin ChatBridgeManager supervisor.
	ChatBridgeManagerConfig struct {
		ProjectID, ScratchRoot   string
		Registry                 *plugins.Registry
		Source                   ChatPluginSource
		Facade                   DeskChatFacade
		ClientFactory            ChatClientFactory
		PollInterval, MaxBackoff time.Duration
		Now                      func() time.Time
	}
	// ChatBridgeStatus reports runtime observability for one managed chat.interactive bridge.
	ChatBridgeStatus struct {
		PluginID      string                        `json:"plugin_id"`
		ChannelID     string                        `json:"channel_id"`
		Running       bool                          `json:"running"`
		DeveloperMode bool                          `json:"developer_mode"`
		WatchedTasks  []string                      `json:"watched_tasks,omitempty"`
		NotifyStats   plugins.NotifyDispatcherStats `json:"notify_stats"`
	}
	managedChatBridge struct {
		pluginID, fingerprint string
		bridge                *ChatBridge
		cleanup               func(context.Context) error
	}
	// ChatBridgeManager dynamically discovers, reconciles, and supervises N simultaneously
	// enabled plugins declaring capability chat.interactive (ADR-0067).
	ChatBridgeManager struct {
		projectID, scratchRoot   string
		reg                      *plugins.Registry
		source                   ChatPluginSource
		pollInterval, maxBackoff time.Duration
		now                      func() time.Time
		mu                       sync.Mutex
		facade                   DeskChatFacade
		clientFactory            ChatClientFactory
		closed                   bool
		bridges                  map[string]*managedChatBridge
	}
	registryChatClient struct {
		reg *plugins.Registry
		rpc ChatRPCInvoker
	}
	liveChatRPC struct {
		mu                                 sync.Mutex
		pluginID, expectedSHA, scratchRoot string
		disc                               plugins.DiscoveredPlugin
		config                             map[string]any
		openSecrets                        func() (map[string]string, error)
		client                             *plugins.Client
		scratchDir                         string
		closed                             bool
	}
)

// NewRegistryChatClient builds a ChatPluginClient dispatching validated chat.interactive and notify/send RPCs.
func NewRegistryChatClient(reg *plugins.Registry, rpc ChatRPCInvoker) ChatPluginClient {
	return &registryChatClient{reg: reg, rpc: rpc}
}
func (c *registryChatClient) callRPC(ctx context.Context, pluginID, method string, preErr error, params, out any, post func() error) error {
	if preErr != nil {
		return preErr
	}
	if c == nil || c.rpc == nil {
		return fmt.Errorf("chat bridge: RPC invoker unavailable for %s", strings.TrimSpace(pluginID))
	}
	if err := c.rpc.Call(ctx, method, params, out); err != nil {
		return err
	}
	if post != nil {
		return post()
	}
	return nil
}
func (c *registryChatClient) PollOnce(ctx context.Context, pluginID string, p pluginapi.ChatPollOnceParams) (pluginapi.ChatPollOnceResult, error) {
	var res pluginapi.ChatPollOnceResult
	return res, c.callRPC(ctx, pluginID, pluginapi.MethodChatPollOnce, p.Validate(), p, &res, res.Validate)
}
func (c *registryChatClient) Reply(ctx context.Context, pluginID string, p pluginapi.ChatReplyParams) (pluginapi.ChatReplyResult, error) {
	var res pluginapi.ChatReplyResult
	return res, c.callRPC(ctx, pluginID, pluginapi.MethodChatReply, cmp.Or(p.Validate(), plugins.CheckOutboundCommentSafe(p.Text)), p, &res, res.Validate)
}
func (c *registryChatClient) EditMessage(ctx context.Context, pluginID string, p pluginapi.ChatEditMessageParams) (pluginapi.ChatEditMessageResult, error) {
	var res pluginapi.ChatEditMessageResult
	return res, c.callRPC(ctx, pluginID, pluginapi.MethodChatEditMessage, cmp.Or(p.Validate(), plugins.CheckOutboundCommentSafe(p.Text)), p, &res, res.Validate)
}
func (c *registryChatClient) Typing(ctx context.Context, pluginID string, p pluginapi.ChatTypingParams) (pluginapi.ChatTypingResult, error) {
	var res pluginapi.ChatTypingResult
	return res, c.callRPC(ctx, pluginID, pluginapi.MethodChatTyping, p.Validate(), p, &res, nil)
}
func (c *registryChatClient) AckAction(ctx context.Context, pluginID string, p pluginapi.ChatAckActionParams) (pluginapi.ChatAckActionResult, error) {
	var res pluginapi.ChatAckActionResult
	return res, c.callRPC(ctx, pluginID, pluginapi.MethodChatAckAction, p.Validate(), p, &res, nil)
}
func (c *registryChatClient) SendNotification(ctx context.Context, pluginID string, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	if c == nil {
		return pluginapi.NotifySendResult{}, fmt.Errorf("chat bridge: client unavailable for %s", strings.TrimSpace(pluginID))
	}
	if err := cmp.Or(p.Validate(), plugins.CheckOutboundNotifySafe(ctx, p)); err != nil {
		return pluginapi.NotifySendResult{}, err
	}
	if c.rpc == nil && c.reg != nil {
		return c.reg.SendNotification(ctx, p)
	}
	var res pluginapi.NotifySendResult
	if err := c.callRPC(ctx, pluginID, pluginapi.MethodNotifySend, nil, p, &res, nil); err != nil {
		return pluginapi.NotifySendResult{}, err
	}
	res.MessageID, _ = plugins.SanitizeEgressText(res.MessageID)
	res.Provider, _ = plugins.SanitizeEgressText(cmp.Or(res.Provider, strings.TrimSpace(pluginID)))
	return res, nil
}

// NewChatBridgeManager constructs a dynamic capability-driven supervisor for N chat.interactive plugins.
func NewChatBridgeManager(cfg ChatBridgeManagerConfig) *ChatBridgeManager {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &ChatBridgeManager{
		projectID: cmp.Or(strings.TrimSpace(cfg.ProjectID), "local"), scratchRoot: strings.TrimSpace(cfg.ScratchRoot),
		reg: cfg.Registry, source: cfg.Source, facade: cfg.Facade, clientFactory: cfg.ClientFactory,
		pollInterval: cfg.PollInterval, maxBackoff: cfg.MaxBackoff, now: nowFn, bridges: make(map[string]*managedChatBridge),
	}
}
func (m *ChatBridgeManager) SetFacade(facade DeskChatFacade) {
	if m != nil {
		m.mu.Lock()
		m.facade = facade
		m.mu.Unlock()
		m.ReconcileAll(context.Background())
	}
}
func (m *ChatBridgeManager) SetClientFactory(factory ChatClientFactory) {
	if m != nil {
		m.mu.Lock()
		m.clientFactory = factory
		m.mu.Unlock()
		m.ReconcileAll(context.Background())
	}
}
func (m *ChatBridgeManager) ReconcileAll(ctx context.Context) {
	if m == nil || m.source == nil {
		return
	}
	ctx = cmp.Or(ctx, context.Background())
	desired, ids := map[string]ChatPluginDescriptor{}, []string(nil)
	for _, d := range m.source.ListChatPlugins() {
		if id := cmp.Or(strings.TrimSpace(d.PluginID), strings.TrimSpace(d.Status.ID)); id != "" {
			d.PluginID = id
			desired[id], ids = d, append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range m.ActivePluginIDs() {
		if _, ok := desired[id]; !ok {
			_ = m.stopPlugin(ctx, id)
		}
	}
	for _, id := range ids {
		m.reconcileDescriptor(ctx, desired[id])
	}
}
func (m *ChatBridgeManager) ReconcilePlugin(ctx context.Context, pluginID string) {
	if pluginID = strings.TrimSpace(pluginID); m == nil || m.source == nil || pluginID == "" {
		return
	}
	ctx = cmp.Or(ctx, context.Background())
	if desc, ok := m.source.GetChatPlugin(pluginID); !ok {
		_ = m.stopPlugin(ctx, pluginID)
	} else {
		desc.PluginID = cmp.Or(strings.TrimSpace(desc.PluginID), pluginID)
		m.reconcileDescriptor(ctx, desc)
	}
}
func (m *ChatBridgeManager) reconcileDescriptor(ctx context.Context, desc ChatPluginDescriptor) {
	id := desc.PluginID
	m.mu.Lock()
	closed, facade, factory, prev := m.closed, m.facade, m.clientFactory, m.bridges[id]
	m.mu.Unlock()
	secList, secErr := m.source.ListSecretStatus(id)
	cfg, cfgOK := buildChatBridgeConfig(id, desc.Config, m.pollInterval, m.maxBackoff, m.now)
	if closed || facade == nil || !isEligibleChatPlugin(desc.Status) || secErr != nil || !hasAllRequiredManifestSecrets(desc.Discovered.Manifest, secList) || !cfgOK {
		if prev != nil {
			_ = m.stopPlugin(ctx, id)
		}
		return
	}
	fp := computeChatBridgeFingerprint(desc, secList, factory != nil)
	if prev != nil && prev.fingerprint == fp && prev.bridge != nil && prev.bridge.Running() {
		return
	}
	if prev != nil {
		_ = m.stopPlugin(ctx, id)
	}
	m.startPluginBridge(ctx, desc, cfg, fp, facade, factory)
}
func (m *ChatBridgeManager) startPluginBridge(ctx context.Context, desc ChatPluginDescriptor, cfg ChatBridgeConfig, fp string, facade DeskChatFacade, factory ChatClientFactory) {
	id := desc.PluginID
	if store, sErr := facade.ChatStateStore(m.projectID, id); sErr == nil {
		cfg.StateStore = store
	} else {
		slog.Warn(fmt.Sprintf("chat bridge manager (%s): state store unavailable: %v", id, chatSanitizeErrLog(sErr)))
	}
	client, cleanup, err := m.makeClient(factory, desc, cfg)
	bridge, bErr := (*ChatBridge)(nil), error(nil)
	if err == nil && client != nil {
		bridge, bErr = NewChatBridge(client, facade, cfg)
	}
	if err != nil || bErr != nil || bridge == nil {
		if cleanup != nil {
			_ = cleanup(context.Background())
		}
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		if cleanup != nil {
			_ = cleanup(context.Background())
		}
		return
	}
	old := m.bridges[id]
	bridge.Start(context.Background())
	m.bridges[id] = &managedChatBridge{pluginID: id, fingerprint: fp, bridge: bridge, cleanup: cleanup}
	m.mu.Unlock()
	if old != nil {
		_ = stopManagedBridge(ctx, old)
	}
}
func (m *ChatBridgeManager) stopPlugin(ctx context.Context, pluginID string) error {
	m.mu.Lock()
	entry := m.bridges[pluginID]
	delete(m.bridges, pluginID)
	m.mu.Unlock()
	return stopManagedBridge(ctx, entry)
}
func stopManagedBridge(ctx context.Context, entry *managedChatBridge) error {
	if entry == nil {
		return nil
	}
	stopCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), chatBridgeStopTimeout)
	defer cancel()
	var err error
	if entry.bridge != nil {
		err = entry.bridge.Stop(stopCtx)
	}
	if entry.cleanup != nil {
		err = cmp.Or(err, entry.cleanup(stopCtx))
	}
	return err
}
func (m *ChatBridgeManager) Close(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	m.closed = true
	entries := slices.Collect(maps.Values(m.bridges))
	clear(m.bridges)
	m.mu.Unlock()
	var errs []error
	for _, e := range entries {
		errs = append(errs, stopManagedBridge(ctx, e))
	}
	return errors.Join(errs...)
}
func (m *ChatBridgeManager) Bridge(pluginID string) *ChatBridge {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.bridges[strings.TrimSpace(pluginID)]; e != nil {
		return e.bridge
	}
	return nil
}
func (m *ChatBridgeManager) Bridges() []*ChatBridge {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	ids := slices.Sorted(maps.Keys(m.bridges))
	out := make([]*ChatBridge, 0, len(ids))
	for _, id := range ids {
		if b := m.bridges[id].bridge; b != nil {
			out = append(out, b)
		}
	}
	m.mu.Unlock()
	return out
}
func (m *ChatBridgeManager) ActivePluginIDs() []string {
	bridges := m.Bridges()
	ids := make([]string, len(bridges))
	for i, b := range bridges {
		ids[i] = b.PluginID()
	}
	return ids
}
func (m *ChatBridgeManager) Count() int { return len(m.Bridges()) }
func (m *ChatBridgeManager) Snapshot() []ChatBridgeStatus {
	bridges := m.Bridges()
	out := make([]ChatBridgeStatus, len(bridges))
	for i, b := range bridges {
		out[i] = ChatBridgeStatus{PluginID: b.PluginID(), ChannelID: b.ChannelID(), Running: b.Running(), DeveloperMode: b.DeveloperMode(), WatchedTasks: b.ListWatchedTasks(), NotifyStats: b.NotifyStats()}
	}
	return out
}
func (m *ChatBridgeManager) fanOut(fn func(*ChatBridge) error) error {
	var errs []error
	for _, b := range m.Bridges() {
		if err := fn(b); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", b.PluginID(), err))
		}
	}
	return errors.Join(errs...)
}
func (m *ChatBridgeManager) NotifyAll(ctx context.Context, ev pluginapi.NotifyEvent, confidentiality string) error {
	if m == nil || chatIsConfidentialityPrivate(confidentiality) {
		return nil
	}
	return m.fanOut(func(b *ChatBridge) error { return b.Notify(ctx, ev, confidentiality) })
}
func (m *ChatBridgeManager) NotifyActionCardAll(ctx context.Context, card ChatActionCard, dedupeSuffix string) error {
	if m == nil || card.ID <= 0 || chatIsConfidentialityPrivate(card.Confidentiality) {
		return nil
	}
	return m.fanOut(func(b *ChatBridge) error { return b.NotifyActionCard(ctx, card, dedupeSuffix) })
}
func (m *ChatBridgeManager) IsTaskWatchedAny(taskKey string) bool {
	return slices.ContainsFunc(m.Bridges(), func(b *ChatBridge) bool { return b.IsTaskWatched(taskKey) })
}
func (m *ChatBridgeManager) NotifyWatchedTask(ctx context.Context, taskKey string, ev pluginapi.NotifyEvent, confidentiality string) error {
	if m == nil || chatIsConfidentialityPrivate(confidentiality) {
		return nil
	}
	return m.fanOut(func(b *ChatBridge) error {
		if !b.IsTaskWatched(taskKey) {
			return nil
		}
		return b.Notify(ctx, ev, confidentiality)
	})
}
func (m *ChatBridgeManager) RecordProcessedEvents(count int) {
	for _, b := range m.Bridges() {
		b.RecordProcessedEvents(count)
	}
}
func (m *ChatBridgeManager) RecordProcessedEventKind(kind string, count int) {
	for _, b := range m.Bridges() {
		b.RecordProcessedEventKind(kind, count)
	}
}
func (m *ChatBridgeManager) makeClient(factory ChatClientFactory, desc ChatPluginDescriptor, cfg ChatBridgeConfig) (ChatPluginClient, func(context.Context) error, error) {
	if factory != nil {
		return factory(m.reg, desc, cfg)
	}
	if !desc.Discovered.Executable || desc.Discovered.BinaryPath == "" || desc.Status.BinarySHA256 == "" {
		return nil, nil, nil
	}
	rpc := &liveChatRPC{pluginID: desc.PluginID, disc: desc.Discovered, expectedSHA: desc.Status.BinarySHA256, scratchRoot: m.scratchRoot, config: chatFilterNonSecretConfig(desc.Config, desc.Discovered.Manifest), openSecrets: desc.OpenSecrets}
	return NewRegistryChatClient(m.reg, rpc), rpc.Close, nil
}
func isEligibleChatPlugin(st plugins.PluginStatus) bool {
	return st.Enabled && st.Trusted && st.State != plugins.PluginStatePausedDrift && slices.Contains(st.Capabilities, pluginapi.CapabilityChatInteractive)
}
func RequiredManifestSecretKeys(m *pluginapi.Manifest) []string {
	if m == nil {
		return nil
	}
	seen := map[string]struct{}{}
	for _, k := range m.Permissions.Secrets {
		if ck := strings.TrimSpace(k); ck != "" {
			seen[ck] = struct{}{}
		}
	}
	for _, f := range m.ConfigSchema.Fields {
		if f.Secret && f.Required && strings.TrimSpace(f.Name) != "" {
			seen[strings.TrimSpace(f.Name)] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}
func hasAllRequiredManifestSecrets(m *pluginapi.Manifest, statuses []plugins.SecretStatus) bool {
	configured := map[string]bool{}
	for _, s := range statuses {
		if s.Configured {
			configured[strings.TrimSpace(s.Key)] = true
		}
	}
	return !slices.ContainsFunc(RequiredManifestSecretKeys(m), func(k string) bool { return !configured[k] })
}
func buildChatBridgeConfig(pluginID string, cfg map[string]any, pollInterval, maxBackoff time.Duration, now func() time.Time) (ChatBridgeConfig, bool) {
	channelID, users := chatConfigString(cfg, "channel_id", "chat_id"), chatConfigStringSet(cfg, "allowed_user_ids")
	if channelID == "" || len(users) == 0 {
		return ChatBridgeConfig{}, false
	}
	allowDecisions, _ := cfg["allow_remote_decisions"].(bool)
	pollTimeout := defaultChatPollTimeoutSec
	if v, ok := cfg["poll_timeout_seconds"].(float64); ok {
		pollTimeout = int(v)
	} else if v, ok := cfg["poll_timeout_seconds"].(int); ok {
		pollTimeout = v
	}
	return ChatBridgeConfig{
		PluginID: pluginID, PollInterval: pollInterval, MaxBackoff: maxBackoff, PollTimeoutSec: pollTimeout,
		Policy:        plugins.IngressPolicy{AllowedUsers: users, AllowedChannelID: channelID, AllowRemoteDecisions: allowDecisions, RequirePrivateChatForDecisions: true},
		RedactionMode: cmp.Or(pluginapi.NotifyRedactionMode(chatConfigString(cfg, "redaction_mode")), pluginapi.NotifyRedactionSummary),
		NotifyBudget:  coordinator.BudgetConfig{DedupeCooldown: defaultChatNotifyCooldown, Now: now}, Now: now,
	}, true
}
func computeChatBridgeFingerprint(desc ChatPluginDescriptor, secList []plugins.SecretStatus, customFactory bool) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "id=%s|sha=%s|custom=%v|", desc.PluginID, desc.Status.BinarySHA256, customFactory)
	if desc.ConfigDigest != "" {
		_, _ = fmt.Fprintf(h, "cd=%s|", desc.ConfigDigest)
	} else {
		raw, _ := json.Marshal(chatFilterNonSecretConfig(desc.Config, desc.Discovered.Manifest))
		h.Write(raw)
	}
	sorted := slices.Clone(secList)
	slices.SortFunc(sorted, func(a, b plugins.SecretStatus) int { return strings.Compare(a.Key, b.Key) })
	for _, s := range sorted {
		ts := int64(0)
		if s.UpdatedAt != nil {
			ts = s.UpdatedAt.UTC().UnixNano()
		}
		_, _ = fmt.Fprintf(h, "|sec:%s=%v@%d", s.Key, s.Configured, ts)
	}
	return hex.EncodeToString(h.Sum(nil))
}
func chatConfigString(cfg map[string]any, keys ...string) string {
	for _, k := range keys {
		if raw := cfg[k]; raw != nil {
			if s := strings.TrimSpace(fmt.Sprint(raw)); s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}
func chatConfigStringSet(cfg map[string]any, key string) map[string]bool {
	users := map[string]bool{}
	switch list := cfg[key].(type) {
	case []string:
		for _, u := range list {
			if s := strings.TrimSpace(u); s != "" {
				users[s] = true
			}
		}
	case []any:
		for _, item := range list {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				users[strings.TrimSpace(s)] = true
			}
		}
	}
	return users
}
func chatFilterNonSecretConfig(cfg map[string]any, m *pluginapi.Manifest) map[string]any {
	out := maps.Clone(cfg)
	if m != nil && out != nil {
		for _, k := range m.SecretKeys() {
			delete(out, k)
		}
	}
	return out
}
func (r *liveChatRPC) Call(ctx context.Context, method string, params, out any) error {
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
func (r *liveChatRPC) spawnLocked(ctx context.Context) (*plugins.Client, error) {
	var secrets map[string]string
	if r.openSecrets != nil {
		var err error
		if secrets, err = r.openSecrets(); err != nil {
			return nil, err
		}
		defer clear(secrets)
	}
	if r.scratchRoot != "" {
		_ = os.MkdirAll(r.scratchRoot, 0o700)
	}
	scratchDir, err := os.MkdirTemp(r.scratchRoot, "chat-bridge-*")
	if err != nil {
		return nil, err
	}
	var sandbox *plugins.SandboxSpec
	if r.disc.Manifest != nil {
		sandbox = &plugins.SandboxSpec{PluginDir: filepath.Dir(r.disc.BinaryPath), ScratchDir: scratchDir, NetworkMode: map[bool]string{true: "allowlist", false: "none"}[len(r.disc.Manifest.Permissions.Network) > 0], AllowedHosts: slices.Clone(r.disc.Manifest.Permissions.Network)}
	}
	proc, err := plugins.SpawnProcess(context.Background(), plugins.SpawnConfig{PluginID: r.pluginID, BinaryPath: r.disc.BinaryPath, ScratchDir: scratchDir, ExpectedSHA256: r.expectedSHA, RequirePin: true, Sandbox: sandbox, Secrets: secrets})
	if err != nil {
		_ = os.RemoveAll(scratchDir)
		return nil, err
	}
	client := plugins.NewProcessClient(proc)
	initCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), 15*time.Second)
	_, err = client.Initialize(initCtx, pluginapi.InitializeParams{ProtocolVersion: pluginapi.ProtocolVersion, PluginID: r.pluginID, Config: r.config, TempDir: scratchDir, HostInfo: &pluginapi.HostInfo{Name: "vernier", Version: "1"}})
	cancel()
	if err != nil {
		_ = client.Close()
		_ = os.RemoveAll(scratchDir)
		return nil, err
	}
	r.client, r.scratchDir = client, scratchDir
	return client, nil
}
func (r *liveChatRPC) resetLocked() {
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
func (r *liveChatRPC) Close(_ context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.resetLocked()
	return nil
}
