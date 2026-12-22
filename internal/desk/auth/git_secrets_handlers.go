package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck/prpublish"
)

const defaultGitSecretScopeKind = "pr_publish"

// ActorGitSecretSummary is the safe metadata representation of actor_encrypted_secret (never contains plaintext).
type ActorGitSecretSummary struct {
	Provider  string     `json:"provider"`
	Host      string     `json:"host"`
	ScopeKind string     `json:"scope_kind"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// UpsertGitSecretRequest is the JSON request body for PUT /api/auth/git-secrets.
type UpsertGitSecretRequest struct {
	Provider  string     `json:"provider"`
	Host      string     `json:"host"`
	ScopeKind string     `json:"scope_kind,omitempty"`
	Token     string     `json:"token"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// HandleListGitSecrets returns metadata of the caller's stored encrypted Git/PR secrets (never plaintext).
func (a *Credentials) HandleListGitSecrets(w http.ResponseWriter, r *http.Request) {
	p, store, ok := a.requireTokenManagementCaller(w, r)
	if !ok {
		return
	}
	secrets, err := store.ListActorGitSecrets(r.Context(), tokenOwnerActorID(p))
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"secrets": secrets})
}

// HandleUpsertGitSecret encrypts a caller-supplied Git/PR token using VRN_MASTER_KEY and stores it.
func (a *Credentials) HandleUpsertGitSecret(w http.ResponseWriter, r *http.Request) {
	p, store, ok := a.requireTokenManagementCaller(w, r)
	if !ok {
		return
	}
	var req UpsertGitSecretRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, deskkit.MaxAPIBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос сохранения секрета.")
		return
	}
	provider, host, scopeKind, err := normalizeGitSecretTarget(req.Provider, req.Host, req.ScopeKind)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	token := strings.TrimSpace(req.Token)
	if token == "" {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Не указан токен для сохранения.")
		return
	}
	cipher, err := prpublish.ParseSecretCipherFromEnv(os.Getenv("VRN_MASTER_KEY"))
	if err != nil {
		msg := "некорректный формат VRN_MASTER_KEY: ожидается 32-байтный AES-256 ключ в hex или base64"
		if errors.Is(err, prpublish.ErrMissingMasterKey) {
			msg = "шифрование секретов недоступно: не задана переменная VRN_MASTER_KEY"
		}
		deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, msg)
		return
	}
	actorID := tokenOwnerActorID(p)
	sealed, err := cipher.Encrypt([]byte(token), prpublish.SecretAAD{
		ActorID:  actorID,
		Provider: provider,
		Host:     host,
	})
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	row, err := dbgen.New(store.db).IdentityUpsertActorSecret(r.Context(), dbgen.IdentityUpsertActorSecretParams{
		ActorID:    actorID,
		Provider:   provider,
		Host:       host,
		ScopeKind:  scopeKind,
		KeyID:      sealed.KeyID,
		Nonce:      sealed.Nonce,
		Ciphertext: sealed.Ciphertext,
		ExpiresAt:  req.ExpiresAt,
	})
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	store.logAuditBestEffort(r.Context(), actorID, "git_secret_saved", "actor_encrypted_secret", provider+"/"+host+"/"+scopeKind, "ok", map[string]any{
		"provider":   provider,
		"host":       host,
		"scope_kind": scopeKind,
		"key_id":     sealed.KeyID,
	})
	deskkit.WriteJSON(w, http.StatusOK, ActorGitSecretSummary{
		Provider:  row.Provider,
		Host:      row.Host,
		ScopeKind: row.ScopeKind,
		ExpiresAt: row.ExpiresAt,
		UpdatedAt: row.UpdatedAt,
	})
}

// HandleDeleteGitSecret deletes one of the caller's stored encrypted Git/PR secrets.
func (a *Credentials) HandleDeleteGitSecret(w http.ResponseWriter, r *http.Request) {
	p, store, ok := a.requireTokenManagementCaller(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	provider, host, scopeKind, err := normalizeGitSecretTarget(q.Get("provider"), q.Get("host"), q.Get("scope_kind"))
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	actorID := tokenOwnerActorID(p)
	if err := dbgen.New(store.db).IdentityDeleteActorSecret(r.Context(), dbgen.IdentityDeleteActorSecretParams{
		ActorID:   actorID,
		Provider:  provider,
		Host:      host,
		ScopeKind: scopeKind,
	}); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	store.logAuditBestEffort(r.Context(), actorID, "git_secret_deleted", "actor_encrypted_secret", provider+"/"+host+"/"+scopeKind, "ok", map[string]any{
		"provider":   provider,
		"host":       host,
		"scope_kind": scopeKind,
	})
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{
		"deleted":    true,
		"provider":   provider,
		"host":       host,
		"scope_kind": scopeKind,
	})
}

// ListActorGitSecrets returns metadata rows for actor_encrypted_secret without exposing ciphertext or nonce.
func (s *IdentityStore) ListActorGitSecrets(ctx context.Context, actorID string) ([]ActorGitSecretSummary, error) {
	if s == nil || s.db == nil {
		return nil, ErrIdentityStoreUnavailable
	}
	rows, err := dbgen.New(s.db).IdentityListActorSecrets(ctx, strings.TrimSpace(actorID))
	if err != nil {
		return nil, err
	}
	out := make([]ActorGitSecretSummary, 0, len(rows))
	for _, row := range rows {
		out = append(out, ActorGitSecretSummary{
			Provider:  row.Provider,
			Host:      row.Host,
			ScopeKind: row.ScopeKind,
			ExpiresAt: row.ExpiresAt,
			UpdatedAt: row.UpdatedAt,
		})
	}
	return out, nil
}

func normalizeGitSecretTarget(rawProvider, rawHost, rawScope string) (provider, host, scopeKind string, err error) {
	provider = strings.ToLower(strings.TrimSpace(rawProvider))
	if !isSupportedGitProvider(provider) {
		return "", "", "", errors.New("укажите поддерживаемый провайдер (github, gitlab, gitea)")
	}
	host = strings.ToLower(strings.TrimSpace(rawHost))
	if host == "" {
		switch provider {
		case "github":
			host = "github.com"
		case "gitlab":
			host = "gitlab.com"
		}
	}
	if host == "" || strings.Contains(host, "://") || strings.ContainsAny(host, "/ \t\r\n\x00") {
		return "", "", "", errors.New("укажите корректное имя хоста Git-провайдера")
	}
	scopeKind = strings.ToLower(strings.TrimSpace(rawScope))
	if scopeKind == "" || scopeKind == "prpublish" {
		scopeKind = defaultGitSecretScopeKind
	}
	if len(scopeKind) > 64 || strings.ContainsAny(scopeKind, " \t\r\n\x00/") {
		return "", "", "", errors.New("некорректный параметр scope_kind")
	}
	return provider, host, scopeKind, nil
}
