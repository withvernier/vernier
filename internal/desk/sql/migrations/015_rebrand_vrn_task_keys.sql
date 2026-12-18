-- Idempotent data migration for ADR-0018: rebrand stored CTX-N task keys to VRN-N.
UPDATE letter
SET title = regexp_replace(title, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g'),
    body  = regexp_replace(body,  '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g')
WHERE title ~ '\mCTX-[1-9][0-9]*\M' OR body ~ '\mCTX-[1-9][0-9]*\M';

UPDATE note
SET title = regexp_replace(title, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g'),
    body  = regexp_replace(body,  '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g')
WHERE title ~ '\mCTX-[1-9][0-9]*\M' OR body ~ '\mCTX-[1-9][0-9]*\M';

UPDATE run_telemetry
SET task_id = regexp_replace(task_id, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g')
WHERE task_id ~ '\mCTX-[1-9][0-9]*\M';

UPDATE context_zones
SET entity_key = regexp_replace(entity_key, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g'),
    title      = regexp_replace(title,      '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g'),
    body       = regexp_replace(body,       '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g'),
    metadata   = regexp_replace(metadata::text, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g')::jsonb
WHERE entity_key ~ '\mCTX-[1-9][0-9]*\M'
   OR title ~ '\mCTX-[1-9][0-9]*\M'
   OR body ~ '\mCTX-[1-9][0-9]*\M'
   OR metadata::text ~ '\mCTX-[1-9][0-9]*\M';

UPDATE git_oob_commit
SET subject = regexp_replace(subject, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g'),
    active_task_overlaps = regexp_replace(active_task_overlaps::text, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g')::jsonb
WHERE subject ~ '\mCTX-[1-9][0-9]*\M'
   OR active_task_overlaps::text ~ '\mCTX-[1-9][0-9]*\M';

ALTER TABLE task DISABLE TRIGGER immutable;
UPDATE task
SET title = regexp_replace(title, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g'),
    closed_reason = CASE WHEN closed_reason IS NOT NULL THEN regexp_replace(closed_reason, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g') ELSE NULL END,
    superseded_by_task = CASE WHEN superseded_by_task IS NOT NULL THEN regexp_replace(superseded_by_task, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g') ELSE NULL END
WHERE title ~ '\mCTX-[1-9][0-9]*\M'
   OR coalesce(closed_reason, '') ~ '\mCTX-[1-9][0-9]*\M'
   OR coalesce(superseded_by_task, '') ~ '\mCTX-[1-9][0-9]*\M';
ALTER TABLE task ENABLE TRIGGER immutable;

ALTER TABLE submission DISABLE TRIGGER immutable;
UPDATE submission
SET body = regexp_replace(body, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g')
WHERE body ~ '\mCTX-[1-9][0-9]*\M';
ALTER TABLE submission ENABLE TRIGGER immutable;

ALTER TABLE desk_spec DISABLE TRIGGER immutable;
UPDATE desk_spec
SET body = regexp_replace(body, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g')
WHERE body ~ '\mCTX-[1-9][0-9]*\M';
ALTER TABLE desk_spec ENABLE TRIGGER immutable;

ALTER TABLE desk_openspec DISABLE TRIGGER immutable;
UPDATE desk_openspec
SET bundle = regexp_replace(bundle::text, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g')::jsonb
WHERE bundle::text ~ '\mCTX-[1-9][0-9]*\M';
ALTER TABLE desk_openspec ENABLE TRIGGER immutable;

ALTER TABLE claim DISABLE TRIGGER immutable;
UPDATE claim
SET statement      = regexp_replace(statement, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g'),
    source_locator = regexp_replace(source_locator::text, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g')::jsonb,
    scope          = regexp_replace(scope::text, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g')::jsonb,
    topic_key      = CASE WHEN topic_key IS NOT NULL THEN regexp_replace(topic_key, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g') ELSE NULL END
WHERE statement ~ '\mCTX-[1-9][0-9]*\M'
   OR source_locator::text ~ '\mCTX-[1-9][0-9]*\M'
   OR scope::text ~ '\mCTX-[1-9][0-9]*\M'
   OR coalesce(topic_key, '') ~ '\mCTX-[1-9][0-9]*\M';
ALTER TABLE claim ENABLE TRIGGER immutable;

ALTER TABLE claim_evidence DISABLE TRIGGER immutable;
UPDATE claim_evidence
SET source_ref = regexp_replace(source_ref::text, '\mCTX-([1-9][0-9]*)\M', 'VRN-\1', 'g')::jsonb
WHERE source_ref::text ~ '\mCTX-[1-9][0-9]*\M';
ALTER TABLE claim_evidence ENABLE TRIGGER immutable;
