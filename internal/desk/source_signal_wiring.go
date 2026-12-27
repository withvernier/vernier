package desk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/plugindesk"
)

const sourceSignalConnectionPrefix = "plugin:"

// appSourceSignalSink bridges validated Signal v1 envelopes from any source plugin
// into Desk's SignalV1Store, wakes SignalPipeline, and enqueues Coordinator Intake.
type appSourceSignalSink struct {
	app *App
}

// NewAppSourceSignalSink constructs the unified vendor-agnostic plugindesk.SourceSignalSink for Desk.
func NewAppSourceSignalSink(a *App) plugindesk.SourceSignalSink {
	if a == nil {
		return nil
	}
	return appSourceSignalSink{app: a}
}

// SourceSignalConnectionID returns the canonical Signal v1 connection ID ("plugin:<plugin_id>")
// for pluginID, or "" if pluginID is invalid.
func SourceSignalConnectionID(pluginID string) string {
	id := strings.TrimSpace(pluginID)
	if id == "" || len(id) > 128 || strings.Contains(id, "..") || strings.ContainsAny(id, "/\\ \t\r\n\x00") {
		return ""
	}
	return sourceSignalConnectionPrefix + id
}

func (s appSourceSignalSink) DeliverSourceSignal(ctx context.Context, delivery plugindesk.SourceSignalDelivery) error {
	if s.app == nil || s.app.db == nil {
		return errors.New("source signal wiring: desk database unavailable")
	}
	pluginID := strings.TrimSpace(delivery.PluginID)
	connID := SourceSignalConnectionID(pluginID)
	if connID == "" {
		return fmt.Errorf("source signal wiring: invalid plugin_id %q", delivery.PluginID)
	}
	project := projectIDForIdentity(s.app)
	store := knowledge.NewSignalV1Store(s.app.db)
	if err := ensureSourceSignalConnection(ctx, s.app, store, project, pluginID, connID, delivery.OriginHost); err != nil {
		return err
	}

	env := normalizeSourceSignalEnvelope(delivery.Signal)
	if err := autoChainSourceSignalReplaces(ctx, s.app, project, connID, &env); err != nil {
		return err
	}

	raw, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("source signal wiring: marshal signal: %w", err)
	}
	receipt, err := store.Receive(ctx, project, connID, knowledge.DeliveredByBoundConnection, raw)
	if err != nil {
		return err
	}
	switch receipt.Status {
	case knowledge.SignalV1Accepted, knowledge.SignalV1WithdrawalRecorded:
		wakeSignalRiver(s.app)
	case knowledge.SignalV1Duplicate, knowledge.SignalV1Paused, knowledge.SignalV1Withdrawn:
		return nil
	default:
		return fmt.Errorf("source signal wiring: signal rejected (%s)", receipt.Status)
	}

	if receipt.Status == knowledge.SignalV1Accepted && env.Op == knowledge.SignalV1Observe {
		if err := enqueueSourceSignalIntake(ctx, s.app, delivery.Scope, env); err != nil {
			return err
		}
	}
	return nil
}

func autoChainSourceSignalReplaces(ctx context.Context, a *App, project, connID string, env *knowledge.SignalV1) error {
	if env.Replaces != "" {
		return nil
	}
	headRow, err := dbgen.New(a.db).GetSignalV1ItemHead(ctx, dbgen.GetSignalV1ItemHeadParams{
		ProjectID:    project,
		ConnectionID: connID,
		Item:         env.Item,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("source signal wiring: lookup signal head: %w", err)
	}
	var prev knowledge.SignalV1
	if json.Unmarshal(headRow.Envelope, &prev) != nil || prev.Revision == "" {
		return nil
	}
	if prev.Revision != env.Revision {
		env.Replaces = prev.Revision
	} else if prev.Replaces != "" {
		env.Replaces = prev.Replaces
	}
	return nil
}

func ensureSourceSignalConnection(
	ctx context.Context,
	a *App,
	store *knowledge.SignalV1Store,
	project, pluginID, connID, originHint string,
) error {
	_, err := store.Connection(ctx, project, connID)
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("source signal wiring: load signal connection: %w", err)
	}
	return store.PutConnection(ctx, knowledge.Connection{
		Project:                project,
		ID:                     connID,
		State:                  knowledge.ConnectionEnabled,
		Mode:                   knowledge.ConnectionWatch,
		DefaultConfidentiality: coordinator.IntakeConfidentialityPublic,
		OriginHost:             resolveSourceOriginHost(a, pluginID, originHint),
	})
}

func resolveSourceOriginHost(a *App, pluginID, originHint string) string {
	if host := plugindesk.NormalizeOriginHost(originHint); host != "" {
		return host
	}
	if a != nil {
		if rt := currentPlugins(a); rt != nil {
			if host := rt.PluginOriginHost(pluginID); host != "" {
				return host
			}
		}
	}
	return fallbackSourceOriginHost(pluginID)
}

func fallbackSourceOriginHost(pluginID string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(pluginID)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r == '-' || r == '.' || r == '_' {
			b.WriteByte('-')
		}
	}
	label := strings.Trim(b.String(), "-")
	if len(label) > 63 {
		label = strings.TrimRight(label[:63], "-")
	}
	return cmp.Or(label, "source") + ".plugin.local"
}

func normalizeSourceSignalEnvelope(sig plugindesk.SourceSignalV1) knowledge.SignalV1 {
	cleanPath := strings.TrimSpace(sig.Path)
	if idx := strings.IndexAny(cleanPath, "?#"); idx >= 0 {
		cleanPath = cleanPath[:idx]
	}
	cleanPath = strings.TrimLeft(cleanPath, "/")
	env := knowledge.SignalV1{
		Schema:   cmp.Or(strings.TrimSpace(sig.Schema), knowledge.SignalV1Schema),
		Op:       knowledge.SignalV1Op(strings.ToLower(strings.TrimSpace(sig.Op))),
		Item:     strings.TrimSpace(sig.Item),
		Revision: strings.TrimSpace(sig.Revision),
		Replaces: strings.TrimSpace(sig.Replaces),
		Thread:   strings.TrimSpace(sig.Thread),
		Title:    strings.TrimSpace(sig.Title),
		Text:     strings.TrimSpace(sig.Text),
		Path:     cleanPath,
	}
	if label := strings.TrimSpace(sig.Author.Label); label != "" {
		env.Author = knowledge.SignalV1Author{
			Label: label,
			Kind:  strings.TrimSpace(sig.Author.Kind),
		}
	}
	return env
}

func enqueueSourceSignalIntake(ctx context.Context, a *App, scope string, env knowledge.SignalV1) error {
	header := strings.TrimSpace(env.Title)
	if s := strings.TrimSpace(scope); s != "" && !strings.Contains(header, s) {
		if header != "" {
			header = s + " — " + header
		} else {
			header = s
		}
	}
	if header == "" {
		header = env.Item
	}
	body := strings.TrimSpace(env.Text)
	if body == "" {
		body = header
	}
	_, err := a.coordination().EnqueueCoordinatorIntake(ctx, coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind:      coordinator.IntakeSourceMCP,
		SourceRef:       env.Item,
		Header:          header,
		Body:            body,
		Confidentiality: coordinator.IntakeConfidentialityPublic,
	})
	if err != nil {
		return fmt.Errorf("source signal wiring: enqueue intake: %w", err)
	}
	return nil
}
