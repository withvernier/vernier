package desk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/plugindesk"
)

const (
	confluenceSignalConnectionID = "plugin:vrn-plugin-confluence"
	defaultConfluenceOriginHost  = "confluence.local"
)

// appConfluenceSink bridges validated Signal v1 envelopes polled by plugindesk.ConfluenceBridge
// into Desk's SignalV1Store (and SignalPipeline River worker) plus Coordinator Intake.
type appConfluenceSink struct {
	app *App
}

func newAppConfluenceSink(a *App) plugindesk.ConfluenceSignalSink {
	if a == nil {
		return nil
	}
	return appConfluenceSink{app: a}
}

func (s appConfluenceSink) DeliverConfluenceSignal(ctx context.Context, baseURL string, sig plugindesk.ConfluenceSignalV1) error {
	if s.app == nil || s.app.db == nil {
		return errors.New("confluence bridge wiring: desk database unavailable")
	}
	project := projectIDForIdentity(s.app)
	store := knowledge.NewSignalV1Store(s.app.db)
	if err := ensureConfluenceSignalConnection(ctx, s.app, store, project, baseURL); err != nil {
		return err
	}

	env := normalizeConfluenceSignalEnvelope(sig)
	if env.Replaces == "" {
		headRow, err := dbgen.New(s.app.db).GetSignalV1ItemHead(ctx, dbgen.GetSignalV1ItemHeadParams{
			ProjectID:    project,
			ConnectionID: confluenceSignalConnectionID,
			Item:         env.Item,
		})
		if err == nil {
			var prev knowledge.SignalV1
			if json.Unmarshal(headRow.Envelope, &prev) == nil && prev.Revision != "" && prev.Revision != env.Revision {
				env.Replaces = prev.Revision
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("confluence bridge wiring: lookup signal head: %w", err)
		}
	}

	raw, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("confluence bridge wiring: marshal signal: %w", err)
	}
	receipt, err := store.Receive(ctx, project, confluenceSignalConnectionID, knowledge.DeliveredByBoundConnection, raw)
	if err != nil {
		return err
	}
	switch receipt.Status {
	case knowledge.SignalV1Accepted, knowledge.SignalV1WithdrawalRecorded:
		wakeSignalRiver(s.app)
	case knowledge.SignalV1Duplicate, knowledge.SignalV1Paused, knowledge.SignalV1Withdrawn:
		return nil
	default:
		return fmt.Errorf("confluence bridge wiring: signal rejected (%s)", receipt.Status)
	}

	if receipt.Status == knowledge.SignalV1Accepted && env.Op == knowledge.SignalV1Observe {
		if err := enqueueConfluenceIntake(ctx, s.app, baseURL, env); err != nil {
			return err
		}
	}
	return nil
}

func ensureConfluenceSignalConnection(ctx context.Context, a *App, store *knowledge.SignalV1Store, project, baseURL string) error {
	_, err := store.Connection(ctx, project, confluenceSignalConnectionID)
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("confluence bridge wiring: load signal connection: %w", err)
	}
	originHost := resolveConfluenceOriginHost(a, baseURL)
	return store.PutConnection(ctx, knowledge.Connection{
		Project:                project,
		ID:                     confluenceSignalConnectionID,
		State:                  knowledge.ConnectionEnabled,
		Mode:                   knowledge.ConnectionWatch,
		DefaultConfidentiality: coordinator.IntakeConfidentialityPublic,
		OriginHost:             originHost,
	})
}

func resolveConfluenceOriginHost(a *App, baseURL string) string {
	if host := parseConfluenceOriginHost(baseURL); host != "" {
		return host
	}
	if a != nil {
		if rt := currentPlugins(a); rt != nil {
			if host := parseConfluenceOriginHost(rt.ConfigString(plugindesk.DefaultConfluencePluginID, "base_url")); host != "" {
				return host
			}
		}
	}
	return defaultConfluenceOriginHost
}

func parseConfluenceOriginHost(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || strings.TrimSpace(u.Hostname()) == "" {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	port := strings.TrimSpace(u.Port())
	if port != "" && port != "443" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return ""
		}
		return net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func normalizeConfluenceSignalEnvelope(sig plugindesk.ConfluenceSignalV1) knowledge.SignalV1 {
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

func enqueueConfluenceIntake(ctx context.Context, a *App, baseURL string, env knowledge.SignalV1) error {
	header := strings.TrimSpace(env.Title)
	if host := parseConfluenceOriginHost(baseURL); host != "" && !strings.Contains(header, host) {
		if header != "" {
			header = host + " — " + header
		} else {
			header = host
		}
	}
	body := strings.TrimSpace(env.Text)
	if body == "" {
		body = cmp.Or(header, env.Item)
	}
	_, err := a.coordination().EnqueueCoordinatorIntake(ctx, coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind:      coordinator.IntakeSourceMCP,
		SourceRef:       env.Item,
		Header:          header,
		Body:            body,
		Confidentiality: coordinator.IntakeConfidentialityPublic,
	})
	if err != nil {
		return fmt.Errorf("confluence bridge wiring: enqueue intake: %w", err)
	}
	return nil
}
