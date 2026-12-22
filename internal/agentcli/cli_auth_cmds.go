package agentcli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"

	"vernier/internal/agentcli/deskclient"
)

// LoginOptions configures `vrn login`.
type LoginOptions struct {
	Server  string
	Project string
	Token   string
	CACert  string
	Profile string
	JSON    bool
}

// LoginResult is the structured output returned by `vrn login --json`.
type LoginResult struct {
	OK              bool   `json:"ok"`
	Server          string `json:"server"`
	BaseURL         string `json:"base_url"`
	Host            string `json:"host"`
	Profile         string `json:"profile"`
	Project         string `json:"project,omitempty"`
	Actor           string `json:"actor,omitempty"`
	ValidatedVia    string `json:"validated_via"`
	CredentialsPath string `json:"credentials_path"`
	ConfigPath      string `json:"config_path"`
}

// LogoutOptions configures `vrn logout`.
type LogoutOptions struct {
	Server  string
	Profile string
	JSON    bool
}

// LogoutResult is the structured output returned by `vrn logout --json`.
type LogoutResult struct {
	OK      bool   `json:"ok"`
	Host    string `json:"host"`
	Removed bool   `json:"removed"`
}

// RunLogin validates a bearer token against a remote vrn-desk server via
// GET /api/auth/me (with fallback to protected GET /api/revision on legacy servers)
// and saves the token in ~/.config/vernier/credentials.json (0600) and the profile in config.yaml.
func RunLogin(ctx context.Context, opts LoginOptions, in io.Reader, out, errOut io.Writer) error {
	server := strings.TrimSpace(opts.Server)
	if server == "" {
		server = strings.TrimSpace(os.Getenv("VRN_SERVER_URL"))
	}
	if server == "" {
		return errors.New("укажите URL удалённого сервера через --server https://... или VRN_SERVER_URL")
	}

	baseURL, origin, projectID, err := deskclient.NormalizeBaseURL(server, opts.Project)
	if err != nil {
		return err
	}
	host, err := deskclient.NormalizeCredentialHost(origin)
	if err != nil {
		return err
	}

	token := strings.TrimSpace(opts.Token)
	if token == "" {
		token = strings.TrimSpace(os.Getenv("VRN_TOKEN"))
	}
	if token == "" {
		token, err = readTokenInteractive(in, errOut)
		if err != nil {
			return err
		}
	}
	if err := validateTokenSyntax(token); err != nil {
		return err
	}

	actorHint := inferTokenActor(token)
	c, err := deskclient.NewRemoteClient(deskclient.RemoteConfig{
		ServerURL: baseURL,
		Project:   projectID,
		Token:     token,
		CACert:    opts.CACert,
		Actor:     actorHint,
	})
	if err != nil {
		return err
	}
	defer c.Close()

	actor, validatedVia, err := validateRemoteLoginToken(ctx, &c)
	if err != nil {
		return err
	}
	if actor == "" {
		actor = actorHint
	}

	if err := deskclient.SaveHostToken(origin, token, actor); err != nil {
		return fmt.Errorf("сохранение токена: %w", err)
	}

	profileName := strings.TrimSpace(opts.Profile)
	if profileName == "" {
		profileName = host
	}
	profile := deskclient.ProfileConfig{
		URL:     origin,
		Project: projectID,
		CACert:  strings.TrimSpace(opts.CACert),
	}
	if err := deskclient.UpsertProfile(profileName, profile, true); err != nil {
		return fmt.Errorf("сохранение профиля: %w", err)
	}

	res := LoginResult{
		OK:              true,
		Server:          origin,
		BaseURL:         baseURL,
		Host:            host,
		Profile:         profileName,
		Project:         projectID,
		Actor:           actor,
		ValidatedVia:    validatedVia,
		CredentialsPath: deskclient.CredentialsPath(),
		ConfigPath:      deskclient.ConfigPath(),
	}
	if opts.JSON {
		return encodeJSON(out, res, true)
	}
	if projectID != "" {
		_, err = fmt.Fprintf(out, "Вход выполнен: %s (проект: %s, профиль: %s, проверка: %s)\n", origin, projectID, profileName, validatedVia)
		return err
	}
	_, err = fmt.Fprintf(out, "Вход выполнен: %s (профиль: %s, проверка: %s)\n", origin, profileName, validatedVia)
	return err
}

// RunLogout performs a best-effort remote POST /api/auth/logout, removes the stored bearer
// token for the target host from credentials.json, and clears current_profile when it matches.
func RunLogout(opts LogoutOptions, out io.Writer) error {
	return RunLogoutContext(context.Background(), opts, out)
}

// RunLogoutContext is the context-aware variant of RunLogout.
func RunLogoutContext(ctx context.Context, opts LogoutOptions, out io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	targetURL, project, caCert, err := resolveLogoutTarget(opts)
	if err != nil {
		return err
	}

	host, err := deskclient.NormalizeCredentialHost(targetURL)
	if err != nil {
		return err
	}
	token := deskclient.LookupHostToken(targetURL)
	if token == "" {
		token = strings.TrimSpace(os.Getenv("VRN_TOKEN"))
	}
	if token != "" {
		revokeRemoteLogoutBestEffort(ctx, targetURL, project, caCert, token)
	}
	removed, err := deskclient.DeleteHostToken(targetURL)
	if err != nil {
		return fmt.Errorf("удаление токена: %w", err)
	}
	if err := deskclient.ClearCurrentProfileIfMatches(targetURL); err != nil {
		return fmt.Errorf("обновление профиля: %w", err)
	}

	res := LogoutResult{
		OK:      true,
		Host:    host,
		Removed: removed,
	}
	if opts.JSON {
		return encodeJSON(out, res, true)
	}
	if removed {
		_, err = fmt.Fprintf(out, "Токен для %s удалён\n", host)
		return err
	}
	_, err = fmt.Fprintf(out, "Сохранённый токен для %s не найден\n", host)
	return err
}

func resolveLogoutTarget(opts LogoutOptions) (targetURL, project, caCert string, err error) {
	targetURL = strings.TrimSpace(opts.Server)
	if targetURL == "" {
		targetURL = strings.TrimSpace(os.Getenv("VRN_SERVER_URL"))
	}
	project = strings.TrimSpace(os.Getenv("VRN_PROJECT"))
	caCert = strings.TrimSpace(os.Getenv("VRN_CA_CERT"))
	cfg, cfgErr := deskclient.LoadCLIConfig()
	if targetURL == "" {
		if cfgErr != nil {
			return "", "", "", cfgErr
		}
		profileName := strings.TrimSpace(opts.Profile)
		if profileName == "" {
			profileName = strings.TrimSpace(cfg.CurrentProfile)
		}
		if profileName != "" {
			if prof, ok := cfg.Profiles[profileName]; ok {
				targetURL = strings.TrimSpace(prof.URL)
				if project == "" {
					project = strings.TrimSpace(prof.Project)
				}
				if caCert == "" {
					caCert = strings.TrimSpace(prof.CACert)
				}
			}
		}
	} else if cfgErr == nil {
		if targetHost, herr := deskclient.NormalizeCredentialHost(targetURL); herr == nil {
			for _, prof := range cfg.Profiles {
				if profHost, perr := deskclient.NormalizeCredentialHost(prof.URL); perr == nil && strings.EqualFold(profHost, targetHost) {
					if project == "" {
						project = strings.TrimSpace(prof.Project)
					}
					if caCert == "" {
						caCert = strings.TrimSpace(prof.CACert)
					}
					break
				}
			}
		}
	}
	if targetURL == "" {
		return "", "", "", errors.New("не указан --server и не найден активный профиль для выхода")
	}
	return targetURL, project, caCert, nil
}

func revokeRemoteLogoutBestEffort(ctx context.Context, serverURL, project, caCert, token string) {
	c, err := deskclient.NewRemoteClient(deskclient.RemoteConfig{
		ServerURL: serverURL,
		Project:   project,
		Token:     token,
		CACert:    caCert,
		Actor:     inferTokenActor(token),
	})
	if err != nil {
		return
	}
	defer c.Close()
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, err := c.DoDeskOnce(reqCtx, http.MethodPost, "/api/auth/logout", nil, token)
	if err != nil || res == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	_ = res.Body.Close()
}

func readTokenInteractive(in io.Reader, errOut io.Writer) (string, error) {
	if in == nil {
		return "", errors.New("укажите токен через --token, VRN_TOKEN или передайте его в stdin")
	}
	if errOut != nil {
		_, _ = fmt.Fprint(errOut, "Токен Vernier (vrn_pat_... / vrn_agt_...): ")
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("чтение токена из stdin: %w", err)
	}
	token := strings.TrimSpace(line)
	if token == "" {
		return "", errors.New("токен не введён: укажите --token или VRN_TOKEN")
	}
	return token, nil
}

func validateTokenSyntax(token string) error {
	if strings.TrimSpace(token) == "" {
		return errors.New("токен не может быть пустым")
	}
	for _, r := range token {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return errors.New("токен содержит недопустимые пробельные или управляющие символы")
		}
	}
	return nil
}

func inferTokenActor(token string) string {
	if strings.HasPrefix(token, "vrn_agt_") {
		return "agent"
	}
	return "operator"
}

func validateRemoteLoginToken(ctx context.Context, c *deskclient.Client) (actor string, endpoint string, err error) {
	res, err := c.DoDesk(ctx, http.MethodGet, "/api/auth/me", nil, "")
	if err != nil {
		return "", "", deskclient.UnwrapProjectIsolationError(err)
	}
	body, readErr := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	_ = res.Body.Close()
	if readErr != nil {
		return "", "", readErr
	}
	switch res.StatusCode {
	case http.StatusOK:
		authActor, ok := parseAuthenticatedAuthMe(body)
		if !ok {
			return "", "", fmt.Errorf("%w: сервер не подтвердил аутентификацию токена на /api/auth/me", deskclient.ErrUnauthorized)
		}
		return authActor, "/api/auth/me", nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", "", fmt.Errorf("%w: сервер отклонил токен на /api/auth/me (HTTP %d)", deskclient.ErrUnauthorized, res.StatusCode)
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return validateViaRevision(ctx, c)
	default:
		return "", "", fmt.Errorf("проверка токена /api/auth/me: HTTP %d", res.StatusCode)
	}
}

func validateViaRevision(ctx context.Context, c *deskclient.Client) (string, string, error) {
	res, err := c.DoDesk(ctx, http.MethodGet, "/api/revision", nil, "")
	if err != nil {
		return "", "", deskclient.UnwrapProjectIsolationError(err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	_ = res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return "", "/api/revision", nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", "", fmt.Errorf("%w: сервер отклонил токен на /api/revision (HTTP %d)", deskclient.ErrUnauthorized, res.StatusCode)
	default:
		return "", "", fmt.Errorf("проверка токена /api/revision: HTTP %d", res.StatusCode)
	}
}

func parseAuthenticatedAuthMe(body []byte) (string, bool) {
	var payload struct {
		Authenticated *bool  `json:"authenticated"`
		ID            string `json:"id"`
		ActorID       string `json:"actor_id"`
		Login         string `json:"login"`
		DisplayName   string `json:"display_name"`
		Role          string `json:"role"`
		Actor         struct {
			ID          string `json:"id"`
			Login       string `json:"login"`
			DisplayName string `json:"display_name"`
		} `json:"actor"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return "", false
	}
	actor := ""
	for _, cand := range []string{
		payload.Actor.Login,
		payload.Actor.DisplayName,
		payload.Actor.ID,
		payload.Login,
		payload.DisplayName,
		payload.ActorID,
		payload.ID,
		payload.Role,
	} {
		if trimmed := strings.TrimSpace(cand); trimmed != "" {
			actor = trimmed
			break
		}
	}
	if payload.Authenticated != nil {
		return actor, *payload.Authenticated
	}
	return actor, actor != ""
}
