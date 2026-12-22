-- Multi-user identity, Git identity binding, membership, sessions, API tokens,
-- AEAD-encrypted secrets, and append-only security audit log queries.

-- name: IdentityUpsertActor :one
INSERT INTO actor (
    id, kind, display_name, avatar_url, git_name, git_email
) VALUES (
    sqlc.arg(id)::text,
    sqlc.arg(kind)::text,
    sqlc.arg(display_name)::text,
    sqlc.arg(avatar_url)::text,
    sqlc.arg(git_name)::text,
    sqlc.arg(git_email)::text
)
ON CONFLICT (id) DO UPDATE SET
    kind = EXCLUDED.kind,
    display_name = EXCLUDED.display_name,
    avatar_url = EXCLUDED.avatar_url,
    git_name = EXCLUDED.git_name,
    git_email = EXCLUDED.git_email,
    updated_at = now()
RETURNING id, kind, display_name, avatar_url, git_name, git_email, disabled_at, created_at, updated_at;

-- name: IdentityGetActor :one
SELECT id, kind, display_name, avatar_url, git_name, git_email, disabled_at, created_at, updated_at
FROM actor
WHERE id = $1;

-- name: IdentityListActors :many
SELECT id, kind, display_name, avatar_url, git_name, git_email, disabled_at, created_at, updated_at
FROM actor
ORDER BY created_at ASC, id ASC;

-- name: IdentityDisableActor :exec
UPDATE actor
SET disabled_at = now(),
    updated_at = now()
WHERE id = $1;

-- name: IdentityUpsertGitIdentity :one
INSERT INTO actor_git_identity (
    actor_id, provider, host, external_subject_id, login, email, email_verified
) VALUES (
    sqlc.arg(actor_id)::text,
    sqlc.arg(provider)::text,
    sqlc.arg(host)::text,
    sqlc.arg(external_subject_id)::text,
    sqlc.arg(login)::text,
    sqlc.arg(email)::text,
    sqlc.arg(email_verified)::boolean
)
ON CONFLICT (provider, host, external_subject_id) DO UPDATE SET
    login = EXCLUDED.login,
    email = EXCLUDED.email,
    email_verified = EXCLUDED.email_verified,
    updated_at = now()
RETURNING id, actor_id, provider, host, external_subject_id, login, email, email_verified, created_at, updated_at;

-- name: IdentityGetGitIdentityBySubject :one
SELECT id, actor_id, provider, host, external_subject_id, login, email, email_verified, created_at, updated_at
FROM actor_git_identity
WHERE provider = $1
  AND host = $2
  AND external_subject_id = $3;

-- name: IdentityListGitIdentitiesByActor :many
SELECT id, actor_id, provider, host, external_subject_id, login, email, email_verified, created_at, updated_at
FROM actor_git_identity
WHERE actor_id = $1
ORDER BY provider ASC, host ASC, id ASC;

-- name: IdentityUpsertProjectMember :one
INSERT INTO project_member (
    project_id, actor_id, role, synced_from_git_perm, synced_at
) VALUES (
    sqlc.arg(project_id)::text,
    sqlc.arg(actor_id)::text,
    sqlc.arg(role)::text,
    sqlc.arg(synced_from_git_perm)::text,
    sqlc.narg(synced_at)::timestamptz
)
ON CONFLICT (project_id, actor_id) DO UPDATE SET
    role = EXCLUDED.role,
    synced_from_git_perm = EXCLUDED.synced_from_git_perm,
    synced_at = EXCLUDED.synced_at,
    updated_at = now()
RETURNING project_id, actor_id, role, synced_from_git_perm, synced_at, created_at, updated_at;

-- name: IdentityGetProjectMemberRole :one
SELECT project_id, actor_id, role, synced_from_git_perm, synced_at, created_at, updated_at
FROM project_member
WHERE project_id = $1
  AND actor_id = $2;

-- name: IdentityListProjectMembers :many
SELECT pm.project_id, pm.actor_id, pm.role, pm.synced_from_git_perm, pm.synced_at,
       pm.created_at, pm.updated_at,
       a.kind AS actor_kind, a.display_name AS actor_display_name,
       a.avatar_url AS actor_avatar_url, a.git_name AS actor_git_name,
       a.git_email AS actor_git_email, a.disabled_at AS actor_disabled_at
FROM project_member pm
JOIN actor a ON a.id = pm.actor_id
WHERE pm.project_id = $1
ORDER BY pm.created_at ASC, pm.actor_id ASC;

-- name: IdentityCountProjectAdmins :one
SELECT count(*)
FROM project_member
WHERE project_id = $1
  AND role = 'admin';

-- name: IdentityDeleteProjectMember :exec
DELETE FROM project_member
WHERE project_id = $1
  AND actor_id = $2;

-- name: IdentityCreateUserSession :one
INSERT INTO user_session (
    token_hash, actor_id, expires_at, user_agent
) VALUES (
    sqlc.arg(token_hash)::text,
    sqlc.arg(actor_id)::text,
    sqlc.arg(expires_at)::timestamptz,
    sqlc.arg(user_agent)::text
)
RETURNING token_hash, actor_id, expires_at, revoked_at, user_agent, last_seen_at, created_at;

-- name: IdentityGetActiveUserSessionByHash :one
SELECT s.token_hash, s.actor_id, s.expires_at, s.revoked_at, s.user_agent, s.last_seen_at, s.created_at,
       a.kind AS actor_kind, a.display_name AS actor_display_name,
       a.avatar_url AS actor_avatar_url, a.git_name AS actor_git_name, a.git_email AS actor_git_email
FROM user_session s
JOIN actor a ON a.id = s.actor_id
WHERE s.token_hash = $1
  AND s.revoked_at IS NULL
  AND s.expires_at > now()
  AND a.disabled_at IS NULL;

-- name: IdentityTouchUserSession :exec
UPDATE user_session
SET last_seen_at = now()
WHERE token_hash = $1
  AND revoked_at IS NULL
  AND (last_seen_at IS NULL OR last_seen_at < now() - interval '1 minute');

-- name: IdentityRevokeUserSession :exec
UPDATE user_session
SET revoked_at = now()
WHERE token_hash = $1
  AND revoked_at IS NULL;

-- name: IdentityRevokeAllActorSessions :exec
UPDATE user_session
SET revoked_at = now()
WHERE actor_id = $1
  AND revoked_at IS NULL;

-- name: IdentityCreateAPIToken :one
INSERT INTO api_token (
    prefix, token_hash, actor_id, role, project_ids, scopes, label, expires_at
) VALUES (
    sqlc.arg(prefix)::text,
    sqlc.arg(token_hash)::text,
    sqlc.arg(actor_id)::text,
    sqlc.arg(role)::text,
    sqlc.arg(project_ids)::text[],
    sqlc.arg(scopes)::text[],
    sqlc.arg(label)::text,
    sqlc.narg(expires_at)::timestamptz
)
RETURNING id, prefix, token_hash, actor_id, role, project_ids, scopes, label, expires_at, revoked_at, last_used_at, created_at;

-- name: IdentityGetActiveAPITokenByHash :one
SELECT t.id, t.prefix, t.token_hash, t.actor_id, t.role, t.project_ids, t.scopes,
       t.label, t.expires_at, t.revoked_at, t.last_used_at, t.created_at,
       a.kind AS actor_kind, a.display_name AS actor_display_name,
       a.avatar_url AS actor_avatar_url, a.git_name AS actor_git_name, a.git_email AS actor_git_email
FROM api_token t
JOIN actor a ON a.id = t.actor_id
WHERE t.token_hash = $1
  AND t.revoked_at IS NULL
  AND (t.expires_at IS NULL OR t.expires_at > now())
  AND a.disabled_at IS NULL;

-- name: IdentityListAPITokensByActor :many
SELECT id, prefix, actor_id, role, project_ids, scopes, label, expires_at, revoked_at, last_used_at, created_at
FROM api_token
WHERE actor_id = $1
ORDER BY created_at DESC, id DESC;

-- name: IdentityTouchAPIToken :exec
UPDATE api_token
SET last_used_at = now()
WHERE id = $1
  AND revoked_at IS NULL
  AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- name: IdentityRevokeAPIToken :exec
UPDATE api_token
SET revoked_at = now()
WHERE id = $1
  AND actor_id = $2
  AND revoked_at IS NULL;

-- name: IdentityUpsertActorSecret :one
INSERT INTO actor_encrypted_secret (
    actor_id, provider, host, scope_kind, key_id, nonce, ciphertext, expires_at
) VALUES (
    sqlc.arg(actor_id)::text,
    sqlc.arg(provider)::text,
    sqlc.arg(host)::text,
    sqlc.arg(scope_kind)::text,
    sqlc.arg(key_id)::text,
    sqlc.arg(nonce)::bytea,
    sqlc.arg(ciphertext)::bytea,
    sqlc.narg(expires_at)::timestamptz
)
ON CONFLICT (actor_id, provider, host, scope_kind) DO UPDATE SET
    key_id = EXCLUDED.key_id,
    nonce = EXCLUDED.nonce,
    ciphertext = EXCLUDED.ciphertext,
    expires_at = EXCLUDED.expires_at,
    updated_at = now()
RETURNING id, actor_id, provider, host, scope_kind, key_id, nonce, ciphertext, expires_at, created_at, updated_at;

-- name: IdentityGetActorSecret :one
SELECT id, actor_id, provider, host, scope_kind, key_id, nonce, ciphertext, expires_at, created_at, updated_at
FROM actor_encrypted_secret
WHERE actor_id = $1
  AND provider = $2
  AND host = $3
  AND scope_kind = $4;

-- name: IdentityListActorSecrets :many
SELECT provider, host, scope_kind, expires_at, updated_at
FROM actor_encrypted_secret
WHERE actor_id = $1
ORDER BY provider, host, scope_kind;

-- name: IdentityDeleteActorSecret :exec
DELETE FROM actor_encrypted_secret
WHERE actor_id = $1
  AND provider = $2
  AND host = $3
  AND scope_kind = $4;

-- name: IdentityInsertSecurityAuditLog :one
INSERT INTO security_audit_log (
    actor_id, action, target_type, target_id, outcome, detail_json
) VALUES (
    sqlc.arg(actor_id)::text,
    sqlc.arg(action)::text,
    sqlc.arg(target_type)::text,
    sqlc.arg(target_id)::text,
    sqlc.arg(outcome)::text,
    sqlc.arg(detail_json)::jsonb
)
RETURNING id, occurred_at, actor_id, action, target_type, target_id, outcome, detail_json;

-- name: IdentityListRecentSecurityAuditLog :many
SELECT id, occurred_at, actor_id, action, target_type, target_id, outcome, detail_json
FROM security_audit_log
ORDER BY occurred_at DESC, id DESC
LIMIT $1;
