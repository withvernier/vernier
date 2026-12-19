package desk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"vernier/internal/desk/coord"
)

type ChiefStreamEvent = coord.ChiefStreamEvent

func writeChiefSSEEvent(w http.ResponseWriter, flusher http.Flusher, ev ChiefStreamEvent) error {
	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, payload); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func (a *App) handleCoordinatorChiefStream(w http.ResponseWriter, r *http.Request) {
	if !principalFromContext(r.Context()).IsOperator() {
		writeSecurityError(w, r, http.StatusForbidden, coordinatorOperatorOnlyMsg)
		return
	}
	var requestedTurnID int64
	if raw := strings.TrimSpace(r.URL.Query().Get("turn_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 0 {
			writeSecurityError(w, r, http.StatusBadRequest, "invalid turn_id")
			return
		}
		requestedTurnID = id
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeSecurityError(w, r, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	rc := http.NewResponseController(w)
	logNonFatalErr("chief.stream.clear_write_deadline", rc.SetWriteDeadline(time.Time{}), http.ErrNotSupported)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	hub := a.chiefEngine().streamHub()
	activeTurnID, replay, ch, unsub := hub.Subscribe(requestedTurnID)
	defer unsub()

	connected := ChiefStreamEvent{
		Type:      "connected",
		TurnID:    activeTurnID,
		Timestamp: hub.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := writeChiefSSEEvent(w, flusher, connected); err != nil {
		return
	}
	for _, ev := range replay {
		if err := writeChiefSSEEvent(w, flusher, ev); err != nil {
			return
		}
	}
	ticker := time.NewTicker(hub.KeepaliveInterval())
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeChiefSSEEvent(w, flusher, ev); err != nil {
				return
			}
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
