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
// GET /api/auth/me (with fallback to GET /api/capabilities) and saves the token
// in ~/.config/vernier/credentials.json (0600) and the profile in config.yaml.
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
	defer c.HTTP.CloseIdleConnections()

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

// RunLogout removes the stored bearer token for the target host from credentials.json
// and clears current_profile in config.yaml when it matches the logged-out host.
func RunLogout(opts LogoutOptions, out io.Writer) error {
	targetURL := strings.TrimSpace(opts.Server)
	if targetURL == "" {
		targetURL = strings.TrimSpace(os.Getenv("VRN_SERVER_URL"))
	}
	if targetURL == "" {
		cfg, err := deskclient.LoadCLIConfig()
		if err != nil {
			return err
		}
		profileName := strings.TrimSpace(opts.Profile)
		if profileName == "" {
			profileName = strings.TrimSpace(cfg.CurrentProfile)
		}
		if profileName != "" {
			if prof, ok := cfg.Profiles[profileName]; ok {
				targetURL = strings.TrimSpace(prof.URL)
			}
		}
	}
	if targetURL == "" {
		return errors.New("не указан --server и не найден активный профиль для выхода")
	}

	host, err := deskclient.NormalizeCredentialHost(targetURL)
	if err != nil {
		return err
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
		return extractActorFromAuthMe(body), "/api/auth/me", nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", "", fmt.Errorf("%w: сервер отклонил токен на /api/auth/me (HTTP %d)", deskclient.ErrUnauthorized, res.StatusCode)
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return validateViaCapabilities(ctx, c)
	default:
		return "", "", fmt.Errorf("проверка токена /api/auth/me: HTTP %d", res.StatusCode)
	}
}

func validateViaCapabilities(ctx context.Context, c *deskclient.Client) (string, string, error) {
	res, err := c.DoDesk(ctx, http.MethodGet, "/api/capabilities", nil, "")
	if err != nil {
		return "", "", deskclient.UnwrapProjectIsolationError(err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	_ = res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return "", "/api/capabilities", nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", "", fmt.Errorf("%w: сервер отклонил токен на /api/capabilities (HTTP %d)", deskclient.ErrUnauthorized, res.StatusCode)
	default:
		return "", "", fmt.Errorf("проверка токена /api/capabilities: HTTP %d", res.StatusCode)
	}
}

func extractActorFromAuthMe(body []byte) string {
	var payload struct {
		ID          string `json:"id"`
		ActorID     string `json:"actor_id"`
		Login       string `json:"login"`
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
		Actor       struct {
			ID          string `json:"id"`
			Login       string `json:"login"`
			DisplayName string `json:"display_name"`
		} `json:"actor"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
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
			return trimmed
		}
	}
	return ""
}
