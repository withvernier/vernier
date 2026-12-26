package pluginapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

const (
	// DefaultMaxConcurrentRequests bounds in-flight concurrent RPC handlers.
	DefaultMaxConcurrentRequests = 16
)

// HandlerFunc handles one JSON-RPC 2.0 plugin method invocation.
type HandlerFunc func(ctx context.Context, params json.RawMessage) (any, error)

// InitContext carries validated plugin configuration and secrets during plugin/initialize.
type InitContext struct {
	Config       map[string]any
	Secrets      map[string]string
	WorkspaceDir string
	TempDir      string
	HostInfo     *HostInfo
}

// ServerOptions configures optional lifecycle callbacks and resource limits for Server.
type ServerOptions struct {
	MaxFrameBytes         int
	MaxConcurrentRequests int
	// Secrets holds pre-loaded out-of-band secrets (for example, read from fd:3)
	// merged into plugin/initialize validation and InitContext.Secrets.
	Secrets      map[string]string
	OnInitialize func(ctx context.Context, init InitContext) error
	OnHealth     func(ctx context.Context) (HealthResult, error)
	OnShutdown   func(ctx context.Context) error
}

// Server dispatches NDJSON JSON-RPC 2.0 plugin requests with strict lifecycle enforcement.
type Server struct {
	manifest Manifest
	opts     ServerOptions

	mu           sync.RWMutex
	handlers     map[string]HandlerFunc
	initialized  bool
	shuttingDown bool
	inflight     map[string]context.CancelFunc

	writeMu sync.Mutex
}

// NewServer validates manifest and constructs a ready-to-configure plugin Server.
func NewServer(manifest Manifest, opts ...ServerOptions) (*Server, error) {
	if err := manifest.Validate(); err != nil {
		return nil, err
	}
	var cfg ServerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.MaxFrameBytes <= 0 {
		cfg.MaxFrameBytes = DefaultMaxFrameBytes
	}
	if cfg.MaxConcurrentRequests <= 0 {
		cfg.MaxConcurrentRequests = DefaultMaxConcurrentRequests
	}
	cfg.Secrets = cloneSecrets(cfg.Secrets)
	return &Server{
		manifest: manifest,
		opts:     cfg,
		handlers: make(map[string]HandlerFunc),
		inflight: make(map[string]context.CancelFunc),
	}, nil
}

// Manifest returns a copy of the plugin's validated Manifest v1.
func (s *Server) Manifest() Manifest {
	return s.manifest
}

// WriteManifestJSON encodes the validated Manifest v1 as JSON to w (for --manifest CLI probes).
func (s *Server) WriteManifestJSON(w io.Writer) error {
	if s == nil {
		return ErrInvalidManifest
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(s.manifest)
}

// Handle registers a capability RPC method handler. Reserved "plugin/*" lifecycle methods cannot be overridden.
func (s *Server) Handle(method string, fn HandlerFunc) error {
	if s == nil {
		return errors.New("pluginapi: nil server")
	}
	trimmed := strings.TrimSpace(method)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return errors.New("pluginapi: method name must be non-empty")
	}
	if strings.HasPrefix(trimmed, "plugin/") {
		return fmt.Errorf("pluginapi: method %q is reserved for plugin lifecycle", trimmed)
	}
	if fn == nil {
		return fmt.Errorf("pluginapi: nil handler for method %q", trimmed)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[trimmed] = fn
	return nil
}

// ServeStdio runs srv over os.Stdin and os.Stdout until EOF, plugin/shutdown, or ctx cancellation.
func ServeStdio(ctx context.Context, srv *Server) error {
	if srv == nil {
		return errors.New("pluginapi: nil server")
	}
	return srv.Serve(ctx, os.Stdin, os.Stdout)
}

// Serve runs the NDJSON JSON-RPC 2.0 loop over r and w.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	if s == nil {
		return errors.New("pluginapi: nil server")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil || w == nil {
		return errors.New("pluginapi: reader and writer are required")
	}

	reader := bufio.NewReaderSize(r, min(64<<10, s.opts.MaxFrameBytes)+2)
	sem := make(chan struct{}, s.opts.MaxConcurrentRequests)
	var wg sync.WaitGroup
	defer func() {
		s.cancelAllInflight()
		wg.Wait()
	}()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		frame, err := ReadFrame(reader, s.opts.MaxFrameBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			if errors.Is(err, ErrFrameTooLarge) {
				_ = s.writeResponse(w, NewErrorResponse(nil, NewRPCError(ErrCodePayloadTooLarge, err.Error())))
				continue
			}
			return err
		}

		req, parseErr := decodeRequestFrame(frame)
		if parseErr != nil {
			_ = s.writeResponse(w, NewErrorResponse(nil, parseErr))
			continue
		}
		if validErr := req.Validate(); validErr != nil {
			if !req.IsNotification() {
				_ = s.writeResponse(w, NewErrorResponse(req.ID, validErr))
			}
			continue
		}

		if stop := s.dispatchFrame(ctx, req, w, sem, &wg); stop {
			return nil
		}
	}
}

func decodeRequestFrame(frame []byte) (Request, *RPCError) {
	var req Request
	if err := json.Unmarshal(frame, &req); err != nil {
		return Request{}, NewRPCError(ErrCodeParse, fmt.Sprintf("parse json: %v", err))
	}
	return req, nil
}

func (s *Server) dispatchFrame(ctx context.Context, req Request, w io.Writer, sem chan struct{}, wg *sync.WaitGroup) bool {
	if req.Method == MethodCancel {
		s.handleCancel(req.Params)
		return false
	}
	if req.Method == MethodShutdown {
		s.cancelAllInflight()
		wg.Wait()
		res, rpcErr := s.handleShutdown(ctx)
		if !req.IsNotification() {
			s.sendOutcome(w, req.ID, res, rpcErr)
		}
		return true
	}
	if isSyncLifecycleMethod(req.Method) {
		res, rpcErr := s.handleSyncLifecycle(ctx, req.Method, req.Params)
		if !req.IsNotification() {
			s.sendOutcome(w, req.ID, res, rpcErr)
		}
		return false
	}

	reqCtx, cancel := context.WithCancel(ctx)
	reqKey := canonicalIDKey(req.ID)
	if reqKey != "" {
		s.registerInflight(reqKey, cancel)
	}

	sem <- struct{}{}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() { <-sem }()
		defer cancel()
		if reqKey != "" {
			defer s.unregisterInflight(reqKey)
		}
		res, rpcErr := s.invokeMethod(reqCtx, req.Method, req.Params)
		if !req.IsNotification() {
			s.sendOutcome(w, req.ID, res, rpcErr)
		}
	}()
	return false
}

func isSyncLifecycleMethod(method string) bool {
	return method == MethodManifest || method == MethodInitialize || method == MethodHealth
}

func (s *Server) handleSyncLifecycle(ctx context.Context, method string, params json.RawMessage) (any, *RPCError) {
	switch method {
	case MethodManifest:
		return s.manifest, nil
	case MethodInitialize:
		return s.handleInitialize(ctx, params)
	case MethodHealth:
		return s.handleHealth(ctx)
	default:
		return nil, NewRPCError(ErrCodeMethodNotFound, "unknown lifecycle method")
	}
}

func (s *Server) handleInitialize(ctx context.Context, raw json.RawMessage) (any, *RPCError) {
	s.mu.Lock()
	if s.initialized {
		s.mu.Unlock()
		return nil, NewRPCError(ErrCodeInvalidRequest, "plugin already initialized")
	}
	fdSecrets := cloneSecrets(s.opts.Secrets)
	s.mu.Unlock()

	var params InitializeParams
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if err := decodeStrictJSON(raw, &params); err != nil {
			return nil, NewRPCError(ErrCodeInvalidParams, fmt.Sprintf("invalid initialize params: %v", err))
		}
	}
	if params.ProtocolVersion != ProtocolVersion {
		return nil, NewRPCError(ErrCodeInvalidParams, fmt.Sprintf("unsupported protocol_version %d (want %d)", params.ProtocolVersion, ProtocolVersion))
	}
	if params.PluginID != "" && params.PluginID != s.manifest.ID {
		return nil, NewRPCError(ErrCodeInvalidParams, fmt.Sprintf("plugin_id mismatch: got %q, want %q", params.PluginID, s.manifest.ID))
	}
	mergedSecrets := mergeSecrets(fdSecrets, params.Secrets)
	if err := s.manifest.ConfigSchema.ValidateConfig(params.Config, mergedSecrets); err != nil {
		return nil, NewRPCError(ErrCodeInvalidParams, err.Error())
	}

	initCtx := InitContext{
		Config:       s.manifest.ConfigSchema.ApplyDefaults(params.Config),
		Secrets:      mergedSecrets,
		WorkspaceDir: params.WorkspaceDir,
		TempDir:      params.TempDir,
		HostInfo:     params.HostInfo,
	}
	if s.opts.OnInitialize != nil {
		if err := s.opts.OnInitialize(ctx, initCtx); err != nil {
			return nil, mapHandlerError(err)
		}
	}

	s.mu.Lock()
	s.initialized = true
	clear(s.opts.Secrets)
	s.opts.Secrets = nil
	s.mu.Unlock()

	return InitializeResult{
		ProtocolVersion: ProtocolVersion,
		Manifest:        s.manifest,
	}, nil
}

func (s *Server) handleHealth(ctx context.Context) (any, *RPCError) {
	if s.opts.OnHealth == nil {
		return HealthResult{Status: HealthStatusOK}, nil
	}
	res, err := s.opts.OnHealth(ctx)
	if err != nil {
		return nil, mapHandlerError(err)
	}
	if strings.TrimSpace(res.Status) == "" {
		res.Status = HealthStatusOK
	}
	return res, nil
}

func (s *Server) handleShutdown(ctx context.Context) (any, *RPCError) {
	s.mu.Lock()
	already := s.shuttingDown
	s.shuttingDown = true
	s.mu.Unlock()
	if !already && s.opts.OnShutdown != nil {
		if err := s.opts.OnShutdown(ctx); err != nil {
			return nil, mapHandlerError(err)
		}
	}
	return ShutdownResult{OK: true}, nil
}

func (s *Server) handleCancel(raw json.RawMessage) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return
	}
	var params CancelParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return
	}
	key := canonicalIDKey(params.ID)
	if key == "" {
		return
	}
	s.mu.RLock()
	cancel := s.inflight[key]
	s.mu.RUnlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Server) invokeMethod(ctx context.Context, method string, params json.RawMessage) (res any, rpcErr *RPCError) {
	defer func() {
		if r := recover(); r != nil {
			res = nil
			rpcErr = NewRPCError(ErrCodeInternal, fmt.Sprintf("handler panic: %v", r))
		}
	}()

	s.mu.RLock()
	initialized := s.initialized
	fn := s.handlers[method]
	s.mu.RUnlock()

	if !initialized {
		return nil, NewRPCError(ErrCodeNotInitialized, "plugin not initialized")
	}
	if fn == nil {
		return nil, NewRPCError(ErrCodeMethodNotFound, fmt.Sprintf("method %q not found", method))
	}
	out, err := fn(ctx, params)
	if err != nil {
		return nil, mapHandlerError(err)
	}
	return out, nil
}

func (s *Server) sendOutcome(w io.Writer, id json.RawMessage, res any, rpcErr *RPCError) {
	var resp Response
	if rpcErr != nil {
		resp = NewErrorResponse(id, rpcErr)
	} else {
		var err error
		resp, err = NewResultResponse(id, res)
		if err != nil {
			resp = NewErrorResponse(id, NewRPCError(ErrCodeInternal, err.Error()))
		}
	}
	_ = s.writeResponse(w, resp)
}

func (s *Server) writeResponse(w io.Writer, resp Response) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return WriteFrame(w, resp, s.opts.MaxFrameBytes)
}

func (s *Server) registerInflight(key string, cancel context.CancelFunc) {
	s.mu.Lock()
	s.inflight[key] = cancel
	s.mu.Unlock()
}

func (s *Server) unregisterInflight(key string) {
	s.mu.Lock()
	delete(s.inflight, key)
	s.mu.Unlock()
}

func (s *Server) cancelAllInflight() {
	s.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.inflight))
	for _, fn := range s.inflight {
		cancels = append(cancels, fn)
	}
	s.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func canonicalIDKey(id json.RawMessage) string {
	trimmed := bytes.TrimSpace(id)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	return string(trimmed)
}

func cloneSecrets(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func mergeSecrets(base, overlay map[string]string) map[string]string {
	if len(base) == 0 && len(overlay) == 0 {
		return nil
	}
	out := make(map[string]string, len(base)+len(overlay))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overlay {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

func mapHandlerError(err error) *RPCError {
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) {
		return rpcErr
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return NewRPCError(ErrCodeTimeout, err.Error())
	}
	if errors.Is(err, ErrInvalidConfig) || errors.Is(err, ErrInvalidFileRef) || errors.Is(err, ErrInvalidFrame) {
		return NewRPCError(ErrCodeInvalidParams, err.Error())
	}
	return NewRPCError(ErrCodeInternal, err.Error())
}
