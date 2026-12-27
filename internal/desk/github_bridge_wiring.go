package desk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/plugindesk"
)

const (
	githubSignalConnectionID = "plugin:vrn-plugin-github"
	defaultGitHubOriginHost  = "github.com"
)

// appGitHubSink bridges validated Signal v1 envelopes polled by plugindesk.GitHubBridge
// into Desk's SignalV1Store (and SignalPipeline River worker) plus Coordinator Intake.
type appGitHubSink struct {
	app *App
}

func newAppGitHubSink(a *App) plugindesk.GitHubSignalSink {
	if a == nil {
		return nil
	}
	return appGitHubSink{app: a}
}

func (s appGitHubSink) DeliverGitHubSignal(ctx context.Context, repository string, sig plugindesk.GitHubSignalV1) error {
	if s.app == nil || s.app.db == nil {
		return errors.New("github bridge wiring: desk database unavailable")
	}
	project := projectIDForIdentity(s.app)
	store := knowledge.NewSignalV1Store(s.app.db)
	if err := ensureGitHubSignalConnection(ctx, s.app, store, project); err != nil {
		return err
	}

	env := normalizeGitHubSignalEnvelope(sig)
	if env.Replaces == "" {
		headRow, err := dbgen.New(s.app.db).GetSignalV1ItemHead(ctx, dbgen.GetSignalV1ItemHeadParams{
			ProjectID:    project,
			ConnectionID: githubSignalConnectionID,
			Item:         env.Item,
		})
		if err == nil {
			var prev knowledge.SignalV1
			if json.Unmarshal(headRow.Envelope, &prev) == nil && prev.Revision != "" && prev.Revision != env.Revision {
				env.Replaces = prev.Revision
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("github bridge wiring: lookup signal head: %w", err)
		}
	}

	raw, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("github bridge wiring: marshal signal: %w", err)
	}
	receipt, err := store.Receive(ctx, project, githubSignalConnectionID, knowledge.DeliveredByBoundConnection, raw)
	if err != nil {
		return err
	}
	switch receipt.Status {
	case knowledge.SignalV1Accepted, knowledge.SignalV1WithdrawalRecorded:
		wakeSignalRiver(s.app)
	case knowledge.SignalV1Duplicate, knowledge.SignalV1Paused, knowledge.SignalV1Withdrawn:
		return nil
	default:
		return fmt.Errorf("github bridge wiring: signal rejected (%s)", receipt.Status)
	}

	if receipt.Status == knowledge.SignalV1Accepted && env.Op == knowledge.SignalV1Observe {
		if err := enqueueGitHubIntake(ctx, s.app, repository, env); err != nil {
			return err
		}
	}
	return nil
}

func ensureGitHubSignalConnection(ctx context.Context, a *App, store *knowledge.SignalV1Store, project string) error {
	_, err := store.Connection(ctx, project, githubSignalConnectionID)
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("github bridge wiring: load signal connection: %w", err)
	}
	originHost := resolveGitHubOriginHost(a)
	return store.PutConnection(ctx, knowledge.Connection{
		Project:                project,
		ID:                     githubSignalConnectionID,
		State:                  knowledge.ConnectionEnabled,
		Mode:                   knowledge.ConnectionWatch,
		DefaultConfidentiality: coordinator.IntakeConfidentialityPublic,
		OriginHost:             originHost,
	})
}

func resolveGitHubOriginHost(a *App) string {
	if a == nil {
		return defaultGitHubOriginHost
	}
	rt := currentPlugins(a)
	if rt == nil {
		return defaultGitHubOriginHost
	}
	raw := strings.TrimSpace(rt.ConfigString(plugindesk.DefaultGitHubPluginID, "base_url"))
	if raw == "" {
		return defaultGitHubOriginHost
	}
	u, err := url.Parse(raw)
	if err != nil || strings.TrimSpace(u.Hostname()) == "" {
		return defaultGitHubOriginHost
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "api.github.com" {
		return defaultGitHubOriginHost
	}
	return host
}

func normalizeGitHubSignalEnvelope(sig plugindesk.GitHubSignalV1) knowledge.SignalV1 {
	cleanPath := strings.TrimSpace(sig.Path)
	if idx := strings.IndexAny(cleanPath, "?#"); idx >= 0 {
		cleanPath = cleanPath[:idx]
	}
	cleanPath = strings.TrimLeft(cleanPath, "/")
	env := knowledge.SignalV1{
		Schema:   cmp.Or(strings.TrimSpace(sig.Schema), knowledge.SignalV1Schema),
		Op:       knowledge.SignalV1Op(strings.TrimSpace(sig.Op)),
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

func enqueueGitHubIntake(ctx context.Context, a *App, repository string, env knowledge.SignalV1) error {
	header := strings.TrimSpace(env.Title)
	if repo := strings.TrimSpace(repository); repo != "" && !strings.Contains(header, repo) {
		header = strings.TrimSpace(repo + " — " + header)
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
		return fmt.Errorf("github bridge wiring: enqueue intake: %w", err)
	}
	return nil
}
