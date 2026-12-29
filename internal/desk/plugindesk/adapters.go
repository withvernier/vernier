package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/plugins"
	"vernier/internal/rag"
	"vernier/internal/research"
	"vernier/internal/runtimeconfig"
	"vernier/pkg/pluginapi"
)

// Typed JSON-RPC 2.0 application error codes returned by vrn-plugin-office.
const (
	officeErrCodeUnsupportedFormat       = -32101
	officeErrCodeOfficeEntryTooLarge     = -32102
	officeErrCodeInvalidOfficeArchive    = -32103
	officeErrCodePDFConverterUnavailable = -32104
	officeErrCodePDFOutputTooLarge       = -32105
)

// PluginConfig configures out-of-process plugin discovery and trust pins from CLI flags or runtimeconfig.
type PluginConfig struct {
	PluginsDir  string
	CustomDir   string
	PinsFile    string
	AllowCustom bool
}

// PluginConfigFromRuntimeConfig converts a typed runtimeconfig.Plugins section into PluginConfig.
func PluginConfigFromRuntimeConfig(cfg runtimeconfig.Plugins) PluginConfig {
	return PluginConfig{
		PluginsDir:  strings.TrimSpace(cfg.Dir),
		CustomDir:   strings.TrimSpace(cfg.CustomDir),
		PinsFile:    strings.TrimSpace(cfg.PinsFile),
		AllowCustom: runtimeconfig.BoolValue(cfg.AllowCustom, false),
	}
}

func effectivePluginsConfig(opts RuntimeOptions) runtimeconfig.Plugins {
	if opts.PluginsConfig != nil {
		return *opts.PluginsConfig
	}
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return snap.Config.Plugins
	}
	if snap, err := runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{
		LookupEnv: filteredPluginsEnvLookup,
	}); err == nil {
		return snap.Config.Plugins
	}
	return runtimeconfig.Plugins{}
}

func filteredPluginsEnvLookup(key string) (string, bool) {
	switch key {
	case "VRN_PLUGINS_DIR", "VRN_PLUGINS_CUSTOM_DIR", "VRN_PLUGINS_ALLOW_CUSTOM",
		"VRN_PLUGINS_PINS_FILE", "VRN_PLUGIN_PINS_FILE":
	default:
		return "", false
	}
	prefix := key + "="
	for _, entry := range os.Environ() {
		if val, ok := strings.CutPrefix(entry, prefix); ok {
			if strings.TrimSpace(val) == "" {
				return "", false
			}
			return val, true
		}
	}
	return "", false
}

// PluginConfigFromEnv resolves out-of-process plugin runtime configuration through runtimeconfig
// (unified compat registry for VRN_PLUGINS_DIR, VRN_PLUGINS_CUSTOM_DIR, VRN_PLUGINS_ALLOW_CUSTOM,
// VRN_PLUGINS_PINS_FILE, and deprecated VRN_PLUGIN_PINS_FILE).
func PluginConfigFromEnv() PluginConfig {
	return PluginConfigFromRuntimeConfig(effectivePluginsConfig(RuntimeOptions{}))
}

// OpenRuntimeWithConfig initializes a per-project Runtime applying optional CLI/env PluginConfig
// overrides (PluginsDir, CustomDir gated by AllowCustom, PinsFile) while preserving persisted
// ciphertext-only state and capability-driven plugin bridge reconciliation.
func OpenRuntimeWithConfig(opts RuntimeOptions, cfg *PluginConfig) (*Runtime, error) {
	if cfg == nil {
		return OpenRuntime(opts)
	}
	disc := plugins.DiscoverOptions{
		PluginsDir: strings.TrimSpace(cfg.PluginsDir),
		RepoRoot:   strings.TrimSpace(opts.RepoRoot),
	}
	if cfg.AllowCustom {
		disc.CustomDir = strings.TrimSpace(cfg.CustomDir)
	}
	if opts.Discover != nil {
		disc = *opts.Discover
	}
	projID := cmp.Or(strings.TrimSpace(opts.ProjectID), "local")
	pinsPath := cmp.Or(
		strings.TrimSpace(cfg.PinsFile),
		strings.TrimSpace(effectivePluginsConfig(opts).PinsFile),
	)
	scratchRoot, statePath := "", ""
	if root := strings.TrimSpace(opts.AuthRoot); root != "" {
		clean := filepath.Clean(root)
		scratchRoot = filepath.Join(clean, "plugins-scratch")
		statePath = filepath.Join(clean, StateFilename)
		pinsPath = cmp.Or(pinsPath, filepath.Join(clean, "plugin-pins.json"))
	} else if home, _ := os.UserHomeDir(); pinsPath == "" && strings.TrimSpace(home) != "" {
		pinsPath = filepath.Join(home, ".vernier", "plugin-pins.json")
	}
	reg, secretBox, hasCustom := opts.Registry, opts.SecretBox, opts.Registry != nil
	if !hasCustom {
		var err error
		if secretBox == nil {
			secretBox, err = resolveSecretBox(opts)
		}
		var pinStore *plugins.PinStore
		if err == nil && pinsPath != "" {
			pinStore = plugins.NewPinStore(filepath.Clean(pinsPath))
		}
		if err == nil {
			reg, err = plugins.NewRegistry(plugins.RegistryOptions{
				Discover: disc, PinStore: pinStore, SecretBox: secretBox,
				ScratchRoot: scratchRoot, ProjectID: projID,
			})
		}
		if err != nil {
			return nil, err
		}
	}
	rt := &Runtime{
		reg: reg, discovered: discoverPluginMap(disc), state: map[string]*persistedPluginState{},
		secretBox: secretBox, statePath: statePath, scratchRoot: scratchRoot,
		projectID: projID, hasCustomReg: hasCustom, chatFacade: opts.ChatFacade,
		sourceOpts: SourceSignalBridgeManagerOptions{Sink: opts.SourceSignalSink},
	}
	if !hasCustom {
		loadPersistedState(rt)
	}
	rt.reconcileChatBridges()
	rt.reconcileSourceBridges()
	return rt, nil
}

// ConfigString returns a trimmed non-secret string config value stored for pluginID, or "".
func (rt *Runtime) ConfigString(pluginID, key string) string {
	if rt == nil || strings.TrimSpace(pluginID) == "" || strings.TrimSpace(key) == "" {
		return ""
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if st := rt.state[pluginID]; st != nil && st.Config != nil {
		if val, ok := st.Config[key].(string); ok {
			return strings.TrimSpace(val)
		}
	}
	return ""
}

func findEnabledCapabilityPlugin(reg *plugins.Registry, cap pluginapi.Capability) (plugins.PluginStatus, bool) {
	if reg == nil {
		return plugins.PluginStatus{}, false
	}
	var matches []plugins.PluginStatus
	for _, st := range reg.List() {
		if st.Enabled && st.Trusted && st.State != plugins.PluginStatePausedDrift && slices.Contains(st.Capabilities, cap) {
			matches = append(matches, st)
		}
	}
	if len(matches) == 0 {
		return plugins.PluginStatus{}, false
	}
	slices.SortFunc(matches, func(a, b plugins.PluginStatus) int { return strings.Compare(a.ID, b.ID) })
	return matches[0], true
}

func hasEnabledPluginCapability(reg *plugins.Registry, cap pluginapi.Capability) bool {
	_, ok := findEnabledCapabilityPlugin(reg, cap)
	return ok
}

func resolveRuntimeRegistry(rtFn func() *Runtime) (*Runtime, *plugins.Registry) {
	if rtFn == nil {
		return nil, nil
	}
	rt := rtFn()
	if rt == nil {
		return nil, nil
	}
	return rt, rt.Registry()
}

// officeBinaryExtractor is a zero-downtime dual-adapter implementing rag.BinaryExtractor.
// When an enabled document.extract plugin is active in Registry, it delegates extraction
// out-of-process; otherwise it falls back seamlessly to the in-process extractor.
type officeBinaryExtractor struct {
	regFn    func() *plugins.Registry
	fallback rag.BinaryExtractor
}

var _ rag.BinaryExtractor = (*officeBinaryExtractor)(nil)

// NewOfficeBinaryExtractor constructs a dual-adapter routing binary extraction through rtFn's
// Registry when an enabled document.extract plugin is active, falling back to fallback otherwise.
func NewOfficeBinaryExtractor(rtFn func() *Runtime, fallback rag.BinaryExtractor) rag.BinaryExtractor {
	return &officeBinaryExtractor{
		regFn: func() *plugins.Registry {
			_, reg := resolveRuntimeRegistry(rtFn)
			return reg
		},
		fallback: fallback,
	}
}

// NewOfficeBinaryExtractorFromRegistry constructs a dual-adapter bound directly to reg.
func NewOfficeBinaryExtractorFromRegistry(reg *plugins.Registry, fallback rag.BinaryExtractor) rag.BinaryExtractor {
	return &officeBinaryExtractor{
		regFn:    func() *plugins.Registry { return reg },
		fallback: fallback,
	}
}

func (e *officeBinaryExtractor) SupportsExt(ext string) bool { return rag.IsBinaryExt(ext) }

func (e *officeBinaryExtractor) ExtractBinary(ctx context.Context, relPath string, data []byte, opts rag.ExtractOptions) (*rag.ExtractedDoc, error) {
	var reg *plugins.Registry
	if e != nil && e.regFn != nil {
		reg = e.regFn()
	}
	if hasEnabledPluginCapability(reg, pluginapi.CapabilityDocumentExtract) {
		res, err := reg.ExtractDocument(ctx, relPath, data, opts.MaxFileBytes)
		if err == nil {
			return convertPluginDocumentResult(res), nil
		}
		if !errors.Is(err, plugins.ErrCapabilityUnavailable) {
			return nil, mapOfficePluginError(err)
		}
	}
	fb := rag.DefaultBinaryExtractor()
	if e != nil {
		if norm := rag.NormalizeBinaryExtractor(e.fallback); norm != nil {
			fb = norm
		}
	}
	return fb.ExtractBinary(ctx, relPath, data, opts)
}

func mapOfficePluginError(err error) error {
	var rpcErr *pluginapi.RPCError
	if !errors.As(err, &rpcErr) {
		return err
	}
	switch rpcErr.Code {
	case officeErrCodeUnsupportedFormat:
		return fmt.Errorf("%w: %w", rag.ErrUnsupportedFormat, err)
	case officeErrCodeOfficeEntryTooLarge:
		return fmt.Errorf("%w: %w", rag.ErrOfficeEntryTooLarge, err)
	case officeErrCodeInvalidOfficeArchive:
		return fmt.Errorf("%w: %w", rag.ErrInvalidOfficeArchive, err)
	case officeErrCodePDFConverterUnavailable:
		return fmt.Errorf("%w: %w", rag.ErrPDFConverterUnavailable, err)
	case officeErrCodePDFOutputTooLarge:
		return fmt.Errorf("%w: %w", rag.ErrPDFOutputTooLarge, err)
	default:
		return err
	}
}

func convertPluginDocumentResult(res *pluginapi.DocumentExtractResult) *rag.ExtractedDoc {
	if res == nil {
		return nil
	}
	doc := &rag.ExtractedDoc{
		Title: res.Title, Markdown: res.Markdown,
		Sections: make([]rag.Section, len(res.Sections)),
		TOC:      make([]rag.TOCEntry, len(res.TOC)),
	}
	for i, s := range res.Sections {
		doc.Sections[i] = rag.Section{
			Level: s.Level, Heading: s.Heading, SectionPath: s.SectionPath,
			Content: s.Content, ByteOffset: s.ByteOffset, ByteLen: s.ByteLen,
		}
	}
	for i, t := range res.TOC {
		doc.TOC[i] = rag.TOCEntry{
			Level: t.Level, Heading: t.Heading, SectionPath: t.SectionPath,
			ByteOffset: t.ByteOffset, ByteLen: t.ByteLen,
		}
	}
	return doc
}

// researchPluginProvider is a zero-downtime dual-adapter implementing research.Provider.
// Out-of-process results always pass defense-in-depth 2D IFC sanitization in Core.
type researchPluginProvider struct {
	regFn      func() *plugins.Registry
	fallback   research.Provider
	fallbackFn func() (research.Provider, error)
}

var _ research.Provider = (*researchPluginProvider)(nil)

// NewResearchPluginProvider constructs a dual-adapter routing research search/fetch through rtFn's
// Registry when an enabled research.search plugin is active, falling back to fallbackFn otherwise.
func NewResearchPluginProvider(rtFn func() *Runtime, fallbackFn func() (research.Provider, error)) research.Provider {
	return &researchPluginProvider{
		regFn: func() *plugins.Registry {
			_, reg := resolveRuntimeRegistry(rtFn)
			return reg
		},
		fallbackFn: fallbackFn,
	}
}

// NewResearchPluginProviderFromRegistry constructs a dual-adapter bound directly to reg and fallback.
func NewResearchPluginProviderFromRegistry(reg *plugins.Registry, fallback research.Provider) research.Provider {
	return &researchPluginProvider{
		regFn:    func() *plugins.Registry { return reg },
		fallback: research.NormalizeProvider(fallback),
	}
}

func (p *researchPluginProvider) resolveFallback() (research.Provider, error) {
	if p != nil {
		if fb := research.NormalizeProvider(p.fallback); fb != nil {
			return fb, nil
		}
		if p.fallbackFn != nil {
			return p.fallbackFn()
		}
	}
	return research.NewDefaultProvider()
}

func (p *researchPluginProvider) Search(ctx context.Context, req research.SearchRequest) (research.SearchResult, error) {
	var reg *plugins.Registry
	if p != nil && p.regFn != nil {
		reg = p.regFn()
	}
	if hasEnabledPluginCapability(reg, pluginapi.CapabilityResearchSearch) {
		res, err := reg.SearchResearch(ctx, pluginapi.ResearchSearchParams{
			Query: req.Query, Sources: slices.Clone(req.Sources),
			Limit: req.Limit, Offline: req.Offline, Refresh: req.Refresh,
		})
		if err == nil {
			papers := make([]research.Paper, len(res.Papers))
			for i, rp := range res.Papers {
				papers[i] = convertPluginResearchPaper(rp)
			}
			query := cmp.Or(res.Query, req.Query)
			sources := slices.Clone(res.Sources)
			return research.SanitizeSearchResult(ctx, research.SearchResult{
				Query:           query,
				QueryHash:       research.ComputeQueryHash(query, sources, req.Limit),
				Sources:         sources,
				Papers:          papers,
				Cached:          res.Cached,
				OfflineFallback: res.OfflineFallback,
				Warnings:        slices.Clone(res.Warnings),
			}), nil
		}
		if !errors.Is(err, plugins.ErrCapabilityUnavailable) {
			return research.SearchResult{}, mapResearchPluginError(err)
		}
	}
	fb, err := p.resolveFallback()
	if err != nil {
		return research.SearchResult{}, err
	}
	return fb.Search(ctx, req)
}

func (p *researchPluginProvider) Fetch(ctx context.Context, rawID string) (research.FetchResult, error) {
	var reg *plugins.Registry
	if p != nil && p.regFn != nil {
		reg = p.regFn()
	}
	if hasEnabledPluginCapability(reg, pluginapi.CapabilityResearchSearch) {
		res, err := reg.FetchResearch(ctx, pluginapi.ResearchFetchParams{PaperID: rawID})
		if err == nil {
			return research.SanitizeFetchResult(ctx, research.FetchResult{
				Paper: convertPluginResearchPaper(res.Paper), Cached: res.Cached,
				OfflineFallback: res.OfflineFallback, Warnings: slices.Clone(res.Warnings),
			}), nil
		}
		if !errors.Is(err, plugins.ErrCapabilityUnavailable) {
			return research.FetchResult{}, mapResearchPluginError(err)
		}
	}
	fb, err := p.resolveFallback()
	if err != nil {
		return research.FetchResult{}, err
	}
	return fb.Fetch(ctx, rawID)
}

func mapResearchPluginError(err error) error {
	var rpcErr *pluginapi.RPCError
	if !errors.As(err, &rpcErr) {
		return err
	}
	msg := strings.ToLower(rpcErr.Message)
	switch rpcErr.Code {
	case pluginapi.ErrCodeUnavailable:
		if strings.Contains(msg, "paper not found") {
			return fmt.Errorf("%w: %w", research.ErrPaperNotFound, err)
		}
	case pluginapi.ErrCodeInvalidParams:
		if strings.Contains(msg, "invalid research paper identifier") || strings.Contains(msg, "malformed") {
			return fmt.Errorf("%w: %w", research.ErrInvalidPaperID, err)
		}
	}
	return err
}

func convertPluginResearchPaper(p pluginapi.ResearchPaper) research.Paper {
	return research.Paper{
		PaperID: p.PaperID, Source: p.Source, DOI: p.DOI, Title: p.Title,
		Authors: slices.Clone(p.Authors), Year: p.Year, Venue: p.Venue,
		Citations: p.Citations, URL: p.URL, Abstract: p.Abstract, IFC: research.DefaultIFCLabels(),
	}
}

// commentPluginPublisher is a zero-downtime dual-adapter implementing deskkit.CommentPublisher.
type commentPluginPublisher struct {
	rtFn     func() *Runtime
	regFn    func() *plugins.Registry
	fallback deskkit.CommentPublisher
}

var _ deskkit.CommentPublisher = (*commentPluginPublisher)(nil)

// NewCommentPluginPublisher constructs a dual-adapter for comment publication.
// Returns nil when fallback is nil and no enabled comment.publish plugin is active,
// preserving deskkit.HasCommentPublisher(pub) == false when comment publishing is unconfigured.
func NewCommentPluginPublisher(rtFn func() *Runtime, fallback deskkit.CommentPublisher) deskkit.CommentPublisher {
	fb := deskkit.NormalizeCommentPublisher(fallback)
	_, reg := resolveRuntimeRegistry(rtFn)
	if fb == nil && !hasEnabledPluginCapability(reg, pluginapi.CapabilityCommentPublish) {
		return nil
	}
	return &commentPluginPublisher{rtFn: rtFn, fallback: fb}
}

// NewCommentPluginPublisherFromRegistry constructs a dual-adapter bound directly to reg.
// Returns nil when fallback is nil and no enabled comment.publish plugin is active.
func NewCommentPluginPublisherFromRegistry(reg *plugins.Registry, fallback deskkit.CommentPublisher) deskkit.CommentPublisher {
	fb := deskkit.NormalizeCommentPublisher(fallback)
	if fb == nil && !hasEnabledPluginCapability(reg, pluginapi.CapabilityCommentPublish) {
		return nil
	}
	return &commentPluginPublisher{
		regFn:    func() *plugins.Registry { return reg },
		fallback: fb,
	}
}

func (p *commentPluginPublisher) runtimeAndRegistry() (*Runtime, *plugins.Registry) {
	if p == nil {
		return nil, nil
	}
	if p.rtFn != nil {
		return resolveRuntimeRegistry(p.rtFn)
	}
	if p.regFn != nil {
		return nil, p.regFn()
	}
	return nil, nil
}

func (p *commentPluginPublisher) BaseURL() string {
	rt, reg := p.runtimeAndRegistry()
	if st, ok := findEnabledCapabilityPlugin(reg, pluginapi.CapabilityCommentPublish); ok && rt != nil {
		if base := rt.ConfigString(st.ID, "base_url"); base != "" {
			return base
		}
	}
	if fb := deskkit.NormalizeCommentPublisher(p.fallback); fb != nil {
		return fb.BaseURL()
	}
	return ""
}

func (p *commentPluginPublisher) PostComment(ctx context.Context, issue, body string) (string, error) {
	_, reg := p.runtimeAndRegistry()
	if hasEnabledPluginCapability(reg, pluginapi.CapabilityCommentPublish) {
		res, err := reg.PublishComment(ctx, issue, body, "")
		if err == nil {
			return res.CommentID, nil
		}
		if !errors.Is(err, plugins.ErrCapabilityUnavailable) {
			return "", err
		}
	}
	if fb := deskkit.NormalizeCommentPublisher(p.fallback); fb != nil {
		return fb.PostComment(ctx, issue, body)
	}
	return "", plugins.ErrCapabilityUnavailable
}
