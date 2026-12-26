package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
)

var (
	liveStreamSSEPollInterval      = 350 * time.Millisecond
	liveStreamSSEKeepaliveInterval = 15 * time.Second
)

type liveStreamQueryInput struct {
	ID           int64  `path:"id" minimum:"1" doc:"Work run or coordinator dispatch identifier"`
	AfterSeq     int64  `query:"after_seq" required:"false" minimum:"0" doc:"Return events strictly after this sequence number"`
	Limit        int    `query:"limit" required:"false" minimum:"0" doc:"Maximum number of events to return"`
	IncludeBlobs string `query:"include_blobs" required:"false" doc:"Include Tier-1 write_blob events (true/false, default true)"`
}

type liveStreamSnapshotOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         WorkerLiveStreamSnapshot
}

type liveStreamSSEConnectedPayload struct {
	SchemaVersion int                            `json:"schema_version"`
	Rev           int64                          `json:"rev"`
	RunID         int64                          `json:"run_id"`
	DispatchID    int64                          `json:"dispatch_id,omitempty"`
	TaskID        string                         `json:"task_id"`
	TaskKey       string                         `json:"task_key,omitempty"`
	Part          string                         `json:"part"`
	Repo          string                         `json:"repo"`
	Mode          string                         `json:"mode"`
	Topology      string                         `json:"topology"`
	Active        bool                           `json:"active"`
	Status        string                         `json:"status"`
	LiveRef       string                         `json:"live_ref"`
	DiffBaseURL   string                         `json:"diff_base_url,omitempty"`
	CursorSeq     int64                          `json:"cursor_seq"`
	Lease         WorkerLiveStreamLease          `json:"lease"`
	Episode       WorkerLiveStreamEpisodeSummary `json:"episode"`
	Checkpoints   []WorkerLiveStreamCheckpoint   `json:"checkpoints"`
	Timestamp     string                         `json:"ts"`
}

type liveStreamSSECompletePayload struct {
	RunID      int64  `json:"run_id"`
	DispatchID int64  `json:"dispatch_id,omitempty"`
	Status     string `json:"status"`
	Active     bool   `json:"active"`
	CursorSeq  int64  `json:"cursor_seq"`
	Timestamp  string `json:"ts"`
}

type liveStreamWakeAdapter struct {
	wake chan struct{}
}

func (a *liveStreamWakeAdapter) Send(_ *sse.Message) error {
	select {
	case a.wake <- struct{}{}:
	default:
	}
	return nil
}

func (*liveStreamWakeAdapter) Flush() error { return nil }

func requireLiveStreamPrincipal(ctx context.Context) error {
	if !deskkit.PrincipalFromContext(ctx).IsOperator() {
		return huma.Error403Forbidden("Доступ к live-стриму активных воркеров разрешён только оператору.")
	}
	return nil
}

func RegisterLiveStreamAPI(api huma.API, svc *Services, isRemote func(context.Context) bool, diffBaseURL func(int64) string) {
	errs := []int{
		http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusServiceUnavailable, http.StatusInternalServerError,
	}
	huma.Register(api, huma.Operation{
		OperationID: "get-run-live-stream",
		Method:      http.MethodGet,
		Path:        "/api/runs/{id}/live-stream",
		Tags:        []string{"Work"},
		Summary:     "Read normalized, sanitized live-stream events for a work_run over EpisodeRecorder and two-tier snapshots (operator-only)",
		Errors:      errs,
	}, func(ctx context.Context, in *liveStreamQueryInput) (*liveStreamSnapshotOutput, error) {
		if err := requireLiveStreamPrincipal(ctx); err != nil {
			return nil, err
		}
		filter, err := buildLiveStreamFilter(in.AfterSeq, in.Limit, in.IncludeBlobs, isRemote != nil && isRemote(ctx))
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		snap, err := svc.ReadRunLiveStream(ctx, in.ID, filter)
		if err != nil {
			return nil, mapLiveStreamErr(err)
		}
		enrichLiveStreamDiffURLs(&snap, diffBaseURL)
		return &liveStreamSnapshotOutput{CacheControl: "no-store", Body: snap}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-dispatch-live-stream",
		Method:      http.MethodGet,
		Path:        "/api/coordinator/dispatches/{id}/live-stream",
		Tags:        []string{"Coordinator"},
		Summary:     "Read normalized, sanitized live-stream events for a coordinator dispatch (operator-only)",
		Errors:      errs,
	}, func(ctx context.Context, in *liveStreamQueryInput) (*liveStreamSnapshotOutput, error) {
		if err := requireLiveStreamPrincipal(ctx); err != nil {
			return nil, err
		}
		filter, err := buildLiveStreamFilter(in.AfterSeq, in.Limit, in.IncludeBlobs, isRemote != nil && isRemote(ctx))
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		snap, err := svc.ReadDispatchLiveStream(ctx, in.ID, filter)
		if err != nil {
			return nil, mapLiveStreamErr(err)
		}
		enrichLiveStreamDiffURLs(&snap, diffBaseURL)
		return &liveStreamSnapshotOutput{CacheControl: "no-store", Body: snap}, nil
	})
}

func RegisterLiveStreamSSE(mux *http.ServeMux, svc *Services, stream EventStream, topics []string, isRemote func(context.Context) bool, diffBaseURL func(int64) string) {
	if stream == nil && svc != nil {
		stream = svc.EventStream
	}
	if len(topics) == 0 && svc != nil && svc.OperatorTopic != "" {
		topics = []string{svc.OperatorTopic}
	}
	mux.HandleFunc("GET /api/runs/{id}/live-stream/events", func(w http.ResponseWriter, r *http.Request) {
		handleWorkerLiveStreamSSE(svc, stream, topics, isRemote, diffBaseURL, w, r, false)
	})
	mux.HandleFunc("GET /api/coordinator/dispatches/{id}/live-stream/events", func(w http.ResponseWriter, r *http.Request) {
		handleWorkerLiveStreamSSE(svc, stream, topics, isRemote, diffBaseURL, w, r, true)
	})
}

func handleWorkerLiveStreamSSE(
	svc *Services,
	stream EventStream,
	topics []string,
	isRemote func(context.Context) bool,
	diffBaseURL func(int64) string,
	w http.ResponseWriter,
	r *http.Request,
	byDispatch bool,
) {
	if !deskkit.PrincipalFromContext(r.Context()).IsOperator() {
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Доступ к live-стриму активных воркеров разрешён только оператору.")
		return
	}
	targetID, afterSeq, includeBlobs, err := parseLiveStreamSSERequest(r)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, "Потоковая передача не поддерживается.")
		return
	}

	loadFull := func(ctx context.Context) (WorkerLiveStreamSnapshot, error) {
		f := WorkerLiveStreamFilter{
			AfterSeq:     0,
			Limit:        1000,
			IncludeBlobs: includeBlobs,
			IsRemote:     isRemote != nil && isRemote(ctx),
		}
		var snap WorkerLiveStreamSnapshot
		var loadErr error
		if byDispatch {
			snap, loadErr = svc.ReadDispatchLiveStream(ctx, targetID, f)
		} else {
			snap, loadErr = svc.ReadRunLiveStream(ctx, targetID, f)
		}
		if loadErr == nil {
			enrichLiveStreamDiffURLs(&snap, diffBaseURL)
		}
		return snap, loadErr
	}
	initial, err := loadFull(r.Context())
	if err != nil {
		writeLiveStreamSSEError(w, r, err)
		return
	}

	rc := http.NewResponseController(w)
	pgops.LogNonFatalErr("live_stream.sse.clear_write_deadline", rc.SetWriteDeadline(time.Time{}), http.ErrNotSupported)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if err := writeLiveSSEFrame(w, flusher, "", "connected", buildConnectedSSEPayload(initial)); err != nil {
		return
	}
	seen, nextSeq := make(map[string]bool, len(initial.Events)), afterSeq
	for _, ev := range initial.Events {
		seen[ev.ID] = true
		if ev.Seq <= afterSeq {
			continue
		}
		if ev.Seq > nextSeq {
			nextSeq = ev.Seq
		}
		if err := writeLiveSSEFrame(w, flusher, strconv.FormatInt(ev.Seq, 10), "live_event", ev); err != nil {
			return
		}
	}
	if !initial.Active {
		_ = writeLiveSSEFrame(w, flusher, "", "complete", buildCompleteSSEPayload(initial, nextSeq))
		return
	}
	streamActiveWorkerSSE(stream, topics, w, r, flusher, loadFull, seen, nextSeq)
}

func streamActiveWorkerSSE(
	stream EventStream,
	topics []string,
	w http.ResponseWriter,
	r *http.Request,
	flusher http.Flusher,
	loadFull func(context.Context) (WorkerLiveStreamSnapshot, error),
	seen map[string]bool,
	nextSeq int64,
) {
	ctx := r.Context()
	wakeCh := make(chan struct{}, 1)
	if stream != nil && len(topics) > 0 {
		subCtx, cancelSub := context.WithCancel(ctx)
		defer cancelSub()
		go func() {
			_ = stream.Subscribe(subCtx, sse.Subscription{
				Client: &liveStreamWakeAdapter{wake: wakeCh},
				Topics: topics,
			})
		}()
	}

	pollTicker := time.NewTicker(liveStreamSSEPollInterval)
	defer pollTicker.Stop()
	keepaliveTicker := time.NewTicker(liveStreamSSEKeepaliveInterval)
	defer keepaliveTicker.Stop()

	flushUpdates := func() bool {
		snap, err := loadFull(ctx)
		if err != nil {
			return false
		}
		for _, ev := range snap.Events {
			if seen[ev.ID] {
				continue
			}
			seen[ev.ID] = true
			nextSeq++
			ev.Seq = nextSeq
			if err := writeLiveSSEFrame(w, flusher, strconv.FormatInt(ev.Seq, 10), "live_event", ev); err != nil {
				return true
			}
		}
		if !snap.Active {
			_ = writeLiveSSEFrame(w, flusher, "", "complete", buildCompleteSSEPayload(snap, nextSeq))
			return true
		}
		return false
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-wakeCh:
			if flushUpdates() {
				return
			}
		case <-pollTicker.C:
			if flushUpdates() {
				return
			}
		case <-keepaliveTicker.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func parseLiveStreamSSERequest(r *http.Request) (id, afterSeq int64, includeBlobs *bool, err error) {
	id, err = strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		return 0, 0, nil, errors.New("идентификатор должен быть положительным целым числом")
	}
	rawAfter := strings.TrimSpace(r.URL.Query().Get("after_seq"))
	if rawAfter == "" {
		rawAfter = strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	}
	if rawAfter != "" {
		afterSeq, err = strconv.ParseInt(rawAfter, 10, 64)
		if err != nil || afterSeq < 0 {
			return 0, 0, nil, errors.New("параметр after_seq / Last-Event-ID должен быть неотрицательным числом")
		}
	}
	includeBlobs, err = parseOptionalBoolParam(r.URL.Query().Get("include_blobs"))
	if err != nil {
		return 0, 0, nil, err
	}
	return id, afterSeq, includeBlobs, nil
}

func buildLiveStreamFilter(afterSeq int64, limit int, rawIncludeBlobs string, isRemote bool) (WorkerLiveStreamFilter, error) {
	includeBlobs, err := parseOptionalBoolParam(rawIncludeBlobs)
	if err != nil {
		return WorkerLiveStreamFilter{}, deskkit.BadRequest(err.Error())
	}
	return WorkerLiveStreamFilter{
		AfterSeq:     afterSeq,
		Limit:        limit,
		IncludeBlobs: includeBlobs,
		IsRemote:     isRemote,
	}, nil
}

func parseOptionalBoolParam(raw string) (*bool, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return nil, nil
	}
	switch trimmed {
	case "true", "1":
		v := true
		return &v, nil
	case "false", "0":
		v := false
		return &v, nil
	default:
		return nil, errors.New("параметр include_blobs должен быть true или false")
	}
}

func buildConnectedSSEPayload(snap WorkerLiveStreamSnapshot) liveStreamSSEConnectedPayload {
	return liveStreamSSEConnectedPayload{
		SchemaVersion: snap.SchemaVersion, Rev: snap.Rev, RunID: snap.RunID, DispatchID: snap.DispatchID,
		TaskID: snap.TaskID, TaskKey: snap.TaskKey, Part: snap.Part, Repo: snap.Repo,
		Mode: snap.Mode, Topology: snap.Topology, Active: snap.Active, Status: snap.Status,
		LiveRef: snap.LiveRef, DiffBaseURL: snap.DiffBaseURL, CursorSeq: snap.CursorSeq,
		Lease: snap.Lease, Episode: snap.Episode, Checkpoints: snap.Checkpoints,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func buildCompleteSSEPayload(snap WorkerLiveStreamSnapshot, cursorSeq int64) liveStreamSSECompletePayload {
	return liveStreamSSECompletePayload{
		RunID: snap.RunID, DispatchID: snap.DispatchID, Status: snap.Status,
		Active: false, CursorSeq: cursorSeq, Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func writeLiveSSEFrame(w http.ResponseWriter, flusher http.Flusher, id, eventName string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if id != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", id); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, raw); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func enrichLiveStreamDiffURLs(snap *WorkerLiveStreamSnapshot, diffBaseURL func(int64) string) {
	if snap == nil || snap.RunID <= 0 || diffBaseURL == nil {
		return
	}
	base := strings.TrimSpace(diffBaseURL(snap.RunID))
	if base == "" {
		return
	}
	snap.DiffBaseURL = base
	formatDiffURL := func(fromTree, toTree string, seq int64) string {
		if fromTree != "" && toTree != "" {
			return fmt.Sprintf("%s?from_tree=%s&to_tree=%s", base, fromTree, toTree)
		}
		if seq > 0 {
			return fmt.Sprintf("%s?to_seq=%d", base, seq)
		}
		return base
	}
	for i := range snap.Checkpoints {
		cp := &snap.Checkpoints[i]
		fromTree := cp.ParentTreeSHA
		if fromTree == "" {
			fromTree = cp.BaseSHA
		}
		cp.DiffURL = formatDiffURL(fromTree, cp.TreeSHA, cp.Seq)
	}
	for i := range snap.Events {
		ev := &snap.Events[i]
		if ev.Kind == LiveEventKindCheckpoint {
			ev.DiffURL = formatDiffURL(ev.FromTreeSHA, ev.TreeSHA, ev.SnapshotSeq)
		}
	}
}

func mapLiveStreamErr(err error) error {
	if errors.Is(err, coord.ErrDispatchNotFound) {
		return huma.Error404NotFound(err.Error())
	}
	return deskkit.MapAPIError(err)
}

func writeLiveStreamSSEError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	msg := deskkit.InternalAPIErrorMessage
	if errors.Is(err, coord.ErrDispatchNotFound) {
		status, msg = http.StatusNotFound, err.Error()
	} else {
		var statusErr huma.StatusError
		if errors.As(deskkit.MapAPIError(err), &statusErr) {
			status, msg = statusErr.GetStatus(), statusErr.Error()
		}
	}
	deskkit.WriteSecurityError(w, r, status, msg)
}
