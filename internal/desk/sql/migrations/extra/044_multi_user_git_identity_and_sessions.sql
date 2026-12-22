-- Multi-user identity, Git account binding, sessions, API tokens,
-- AEAD-encrypted actor secrets, and append-only security audit log (ADR-0048 compliant).

CREATE TABLE IF NOT EXISTS actor (
    id text PRIMARY KEY,
    kind text NOT NULL CHECK (kind IN ('human', 'agent', 'connector', 'system')),
    display_name text NOT NULL DEFAULT '',
    avatar_url text NOT NULL DEFAULT '',
    git_name text NOT NULL DEFAULT '',
    git_email text NOT NULL DEFAULT '',
    disabled_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO actor (id, kind, display_name)
VALUES
    ('local', 'system', 'Local Operator'),
    ('system:green_autopilot', 'system', 'Green Autopilot'),
    ('coordinator:chief', 'system', 'Coordinator Chief')
ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS actor_git_identity (
    id bigserial PRIMARY KEY,
    actor_id text NOT NULL REFERENCES actor(id) ON DELETE CASCADE,
    provider text NOT NULL CHECK (provider IN ('github', 'gitlab', 'gitea')),
    host text NOT NULL,
    external_subject_id text NOT NULL,
    login text NOT NULL DEFAULT '',
    email text NOT NULL DEFAULT '',
    email_verified boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider, host, external_subject_id)
);

CREATE INDEX IF NOT EXISTS actor_git_identity_actor_idx
    ON actor_git_identity (actor_id);

CREATE TABLE IF NOT EXISTS project_member (
    project_id text NOT NULL,
    actor_id text NOT NULL REFERENCES actor(id) ON DELETE CASCADE,
    role text NOT NULL CHECK (role IN ('admin', 'maintainer', 'member', 'viewer')),
    synced_from_git_perm text NOT NULL DEFAULT '',
    synced_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, actor_id)
);

CREATE INDEX IF NOT EXISTS project_member_actor_idx
    ON project_member (actor_id, role);

CREATE TABLE IF NOT EXISTS user_session (
    token_hash text PRIMARY KEY,
    actor_id text NOT NULL REFERENCES actor(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    user_agent text NOT NULL DEFAULT '',
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS user_session_actor_idx
    ON user_session (actor_id, expires_at DESC);

CREATE TABLE IF NOT EXISTS api_token (
    id bigserial PRIMARY KEY,
    prefix text NOT NULL,
    token_hash text NOT NULL UNIQUE,
    actor_id text NOT NULL REFERENCES actor(id) ON DELETE CASCADE,
    role text NOT NULL CHECK (role IN ('admin', 'maintainer', 'member', 'viewer', 'agent', 'connector')),
    project_ids text[] NOT NULL DEFAULT '{}',
    scopes text[] NOT NULL DEFAULT '{}',
    label text NOT NULL DEFAULT '',
    expires_at timestamptz,
    revoked_at timestamptz,
    last_used_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS api_token_actor_idx
    ON api_token (actor_id, id DESC);

CREATE TABLE IF NOT EXISTS actor_encrypted_secret (
    id bigserial PRIMARY KEY,
    actor_id text NOT NULL REFERENCES actor(id) ON DELETE CASCADE,
    provider text NOT NULL,
    host text NOT NULL,
    scope_kind text NOT NULL,
    key_id text NOT NULL,
    nonce bytea NOT NULL,
    ciphertext bytea NOT NULL,
    expires_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (actor_id, provider, host, scope_kind)
);

-- Append-only fact attribution log (ADR-0048: no human productivity/surveillance metrics).
CREATE TABLE IF NOT EXISTS security_audit_log (
    id bigserial PRIMARY KEY,
    occurred_at timestamptz NOT NULL DEFAULT now(),
    actor_id text NOT NULL,
    action text NOT NULL,
    target_type text NOT NULL DEFAULT '',
    target_id text NOT NULL DEFAULT '',
    outcome text NOT NULL DEFAULT 'ok',
    detail_json jsonb NOT NULL DEFAULT '{}'::jsonb
);

CREATE INDEX IF NOT EXISTS security_audit_log_occurred_idx
    ON security_audit_log (occurred_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS security_audit_log_actor_idx
    ON security_audit_log (actor_id, id DESC);

CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON security_audit_log
    FOR EACH ROW EXECUTE FUNCTION reject_edit();

-- Allow review answers from assigned reviewer, system autopilot/chief on 'local',
-- or active project admin/maintainer when reviewer is 'local' or '*'.
CREATE OR REPLACE FUNCTION validate_answer() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM FROM task WHERE id = (SELECT task_id FROM review_request WHERE id = NEW.request_id) FOR UPDATE;
    IF NOT EXISTS (
        SELECT FROM inbox
        WHERE id = NEW.request_id
            AND (
                reviewer = NEW.actor_id
                OR (reviewer = 'local' AND NEW.actor_id IN ('system:green_autopilot', 'coordinator:chief'))
                OR (
                    reviewer IN ('local', '*')
                    AND EXISTS (
                        SELECT 1
                        FROM project_member pm
                        JOIN actor a ON a.id = pm.actor_id
                        WHERE pm.actor_id = NEW.actor_id
                          AND pm.role IN ('admin', 'maintainer')
                          AND a.disabled_at IS NULL
                    )
                )
            )
    )
    THEN RAISE EXCEPTION 'not current or not assigned'; END IF;
    RETURN NEW;
END $$;

-- Preserve critical_history column layout while allowing project members as owners/reviewers.
CREATE OR REPLACE VIEW critical_history AS
SELECT x.*, d.actor_id, d.verdict, d.reason, d.decided_at,
       (
           (
               t.owner_id = 'local'
               OR EXISTS (SELECT 1 FROM project_member pm WHERE pm.actor_id = t.owner_id)
           )
           AND (
               r.reviewer IN ('local', '*')
               OR EXISTS (
                   SELECT 1 FROM project_member pm
                   WHERE pm.actor_id = r.reviewer
                     AND pm.role IN ('admin', 'maintainer')
               )
           )
       ) AS allowed,
       p.plan_rev <> x.plan_rev OR p.verdict IS DISTINCT FROM 'approve'
           OR EXISTS (
               SELECT FROM critical_request newer
               WHERE newer.task_id = x.task_id AND newer.part = x.part AND newer.letter_id > x.letter_id
           ) AS obsolete
FROM critical_request x
JOIN task t ON t.id = x.task_id
JOIN current_plan p ON p.task_id = x.task_id
JOIN review_request r ON r.id = p.request_id
LEFT JOIN critical_decision d ON d.letter_id = x.letter_id;
