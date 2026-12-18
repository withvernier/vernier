CREATE TABLE IF NOT EXISTS message_provenance (
	message_id            bigint PRIMARY KEY REFERENCES letter(id),
	channel               text NOT NULL CHECK (channel IN ('local','system','eml','jira','messenger','mcp','git')),
	sender_kind           text NOT NULL CHECK (sender_kind IN ('human','agent','external_ai','unknown')),
	ingress_principal_id  text,
	author_principal_id   text,
	integrity             text NOT NULL CHECK (integrity IN ('trusted','untrusted')),
	confidentiality       text NOT NULL CHECK (confidentiality IN ('public','private')),
	sanitized_blob_sha256 text REFERENCES desk_blobs(sha256),
	original_sha256       text CHECK (original_sha256 IS NULL OR original_sha256 ~ '^[0-9a-f]{64}$'),
	audit_findings        jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(audit_findings) = 'array'),
	suggested_task_id     uuid REFERENCES task(id),
	received_at           timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON message_provenance
	FOR EACH ROW EXECUTE FUNCTION reject_edit();
CREATE INDEX IF NOT EXISTS idx_message_provenance_suggested_task ON message_provenance(suggested_task_id) WHERE suggested_task_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_message_provenance_blob ON message_provenance(sanitized_blob_sha256) WHERE sanitized_blob_sha256 IS NOT NULL;

INSERT INTO message_provenance (message_id, channel, sender_kind, integrity, confidentiality)
SELECT l.id,
       CASE WHEN m.account = 'maildir' THEN 'eml' ELSE 'local' END,
       'unknown',
       'untrusted',
       CASE WHEN l.private THEN 'private' ELSE 'public' END
FROM letter l
JOIN message m ON m.id = l.id
ON CONFLICT (message_id) DO NOTHING;

CREATE TABLE IF NOT EXISTS claim (
	id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	statement         text NOT NULL CHECK (btrim(statement) <> ''),
	origin_message_id bigint REFERENCES message_provenance(message_id),
	source_locator    jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(source_locator) = 'object'),
	scope             jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(scope) = 'object'),
	topic_key         text,
	integrity         text NOT NULL CHECK (integrity IN ('trusted','untrusted')),
	confidentiality   text NOT NULL CHECK (confidentiality IN ('public','private')),
	created_at        timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON claim
	FOR EACH ROW EXECUTE FUNCTION reject_edit();
CREATE INDEX IF NOT EXISTS idx_claim_origin_message ON claim(origin_message_id);
CREATE INDEX IF NOT EXISTS idx_claim_topic_key ON claim(topic_key) WHERE topic_key IS NOT NULL;

CREATE TABLE IF NOT EXISTS claim_evidence (
	id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	claim_id        uuid NOT NULL REFERENCES claim(id),
	kind            text NOT NULL CHECK (kind IN ('observation','attestation','decision')),
	relation        text NOT NULL CHECK (relation IN ('supports','contradicts','supersedes')),
	source_ref      jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(source_ref) = 'object'),
	actor_id        text,
	integrity       text NOT NULL CHECK (integrity IN ('trusted','untrusted')),
	confidentiality text NOT NULL CHECK (confidentiality IN ('public','private')),
	input_digest    text CHECK (input_digest IS NULL OR input_digest ~ '^[0-9a-f]{64}$'),
	valid_from      timestamptz,
	valid_until     timestamptz,
	recorded_at     timestamptz NOT NULL DEFAULT clock_timestamp(),
	supersedes_id   uuid REFERENCES claim_evidence(id),
	CHECK (valid_until IS NULL OR valid_from IS NULL OR valid_until > valid_from),
	CHECK ((relation = 'supersedes') = (supersedes_id IS NOT NULL)),
	CHECK (supersedes_id IS NULL OR supersedes_id <> id)
);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON claim_evidence
	FOR EACH ROW EXECUTE FUNCTION reject_edit();
CREATE INDEX IF NOT EXISTS idx_claim_evidence_claim_recorded ON claim_evidence(claim_id, recorded_at ASC);
