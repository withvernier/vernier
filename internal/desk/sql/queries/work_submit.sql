-- Queries from internal/desk/work_submit.go (lifecycle, provenance, message receive)

-- name: SubmitCancelPendingHandoffs :exec
UPDATE run_handoff
SET status = 'cancelled', resolved_at = clock_timestamp()
WHERE task_id = $1 AND status = 'pending';

-- name: SubmitSupersedeActiveRuns :exec
UPDATE work_run
SET ended_at = clock_timestamp(), outcome = 'superseded'
WHERE task_id = $1 AND ended_at IS NULL;

-- name: SubmitSupersedeAffectedActiveRuns :exec
UPDATE work_run u
SET ended_at = clock_timestamp(), hold_active = false, outcome = 'superseded'
FROM review_request r
WHERE r.id = $1
  AND r.part IS NULL
  AND u.task_id = r.task_id
  AND u.ended_at IS NULL
  AND u.plan_rev <> r.plan_rev
  AND NOT EXISTS (
      SELECT 1
      FROM part_basis old_pb
      JOIN part_basis new_pb
        ON new_pb.task_id = u.task_id
       AND new_pb.plan_rev = r.plan_rev
       AND new_pb.part = u.part
      LEFT JOIN desk_scope old_ds
        ON old_ds.task_id = u.task_id
       AND old_ds.plan_rev = u.plan_rev
       AND old_ds.part = u.part
      LEFT JOIN desk_scope new_ds
        ON new_ds.task_id = u.task_id
       AND new_ds.plan_rev = r.plan_rev
       AND new_ds.part = u.part
      WHERE old_pb.task_id = u.task_id
        AND old_pb.plan_rev = u.plan_rev
        AND old_pb.part = u.part
        AND old_pb.criteria IS NOT DISTINCT FROM new_pb.criteria
        AND old_pb.target_branches IS NOT DISTINCT FROM new_pb.target_branches
        AND old_pb.required_checks IS NOT DISTINCT FROM new_pb.required_checks
        AND COALESCE(old_ds.paths, '[]'::jsonb) IS NOT DISTINCT FROM COALESCE(new_ds.paths, '[]'::jsonb)
  );

-- name: SubmitCancelPendingHandoffsForEndedRuns :exec
UPDATE run_handoff h
SET status = 'cancelled', resolved_at = clock_timestamp()
FROM review_request r, work_run u
WHERE r.id = $1
  AND r.part IS NULL
  AND h.task_id = r.task_id
  AND h.run_id = u.id
  AND h.status = 'pending'
  AND u.ended_at IS NOT NULL;

-- name: SubmitAdvanceUnaffectedRunsForApprovedPlans :exec
UPDATE work_run u
SET plan_rev = r.plan_rev
FROM review_request r
JOIN decision d ON d.request_id = r.id AND d.verdict = 'approve'
JOIN current_plan cp ON cp.task_id = r.task_id AND cp.plan_rev = r.plan_rev AND cp.verdict = 'approve'
WHERE r.id = ANY(sqlc.arg(request_ids)::bigint[])
  AND r.part IS NULL
  AND u.task_id = r.task_id
  AND u.ended_at IS NULL
  AND u.plan_rev < r.plan_rev
  AND EXISTS (
      SELECT 1
      FROM part_basis old_pb
      JOIN part_basis new_pb
        ON new_pb.task_id = u.task_id
       AND new_pb.plan_rev = r.plan_rev
       AND new_pb.part = u.part
      LEFT JOIN desk_scope old_ds
        ON old_ds.task_id = u.task_id
       AND old_ds.plan_rev = u.plan_rev
       AND old_ds.part = u.part
      LEFT JOIN desk_scope new_ds
        ON new_ds.task_id = u.task_id
       AND new_ds.plan_rev = r.plan_rev
       AND new_ds.part = u.part
      WHERE old_pb.task_id = u.task_id
        AND old_pb.plan_rev = u.plan_rev
        AND old_pb.part = u.part
        AND old_pb.criteria IS NOT DISTINCT FROM new_pb.criteria
        AND old_pb.target_branches IS NOT DISTINCT FROM new_pb.target_branches
        AND old_pb.required_checks IS NOT DISTINCT FROM new_pb.required_checks
        AND COALESCE(old_ds.paths, '[]'::jsonb) IS NOT DISTINCT FROM COALESCE(new_ds.paths, '[]'::jsonb)
  );

-- name: SubmitSupersedeRemainingStaleRunsForApprovedPlans :exec
UPDATE work_run u
SET ended_at = clock_timestamp(), hold_active = false, outcome = 'superseded'
FROM review_request r
JOIN decision d ON d.request_id = r.id AND d.verdict = 'approve'
JOIN current_plan cp ON cp.task_id = r.task_id AND cp.plan_rev = r.plan_rev AND cp.verdict = 'approve'
WHERE r.id = ANY(sqlc.arg(request_ids)::bigint[])
  AND r.part IS NULL
  AND u.task_id = r.task_id
  AND u.ended_at IS NULL
  AND u.plan_rev <> r.plan_rev;

-- name: SubmitSyncPendingHandoffsForApprovedPlans :exec
UPDATE run_handoff h
SET plan_rev = u.plan_rev
FROM review_request r
JOIN decision d ON d.request_id = r.id AND d.verdict = 'approve'
JOIN current_plan cp ON cp.task_id = r.task_id AND cp.plan_rev = r.plan_rev AND cp.verdict = 'approve',
work_run u
WHERE r.id = ANY(sqlc.arg(request_ids)::bigint[])
  AND r.part IS NULL
  AND h.task_id = r.task_id
  AND h.run_id = u.id
  AND h.part = u.part
  AND h.status = 'pending'
  AND u.ended_at IS NULL
  AND h.plan_rev <> u.plan_rev;

-- name: SubmitCancelPendingHandoffsForApprovedPlans :exec
UPDATE run_handoff h
SET status = 'cancelled', resolved_at = clock_timestamp()
FROM review_request r
JOIN decision d ON d.request_id = r.id AND d.verdict = 'approve'
JOIN current_plan cp ON cp.task_id = r.task_id AND cp.plan_rev = r.plan_rev AND cp.verdict = 'approve',
work_run u
WHERE r.id = ANY(sqlc.arg(request_ids)::bigint[])
  AND r.part IS NULL
  AND h.task_id = r.task_id
  AND h.run_id = u.id
  AND h.status = 'pending'
  AND u.ended_at IS NOT NULL;

-- name: SubmitGetInboxTaskID :one
SELECT task_id::text AS task_id
FROM inbox
WHERE id = $1;

-- name: SubmitInsertMessageProvenance :exec
INSERT INTO message_provenance (
    message_id, channel, sender_kind, ingress_principal_id, author_principal_id,
    integrity, confidentiality, sanitized_blob_sha256, original_sha256,
    audit_findings, suggested_task_id
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11);

-- name: SubmitGetReplyParent :one
SELECT m.thread_key,
       COALESCE(mt.task_id::text, '')::text AS task_id,
       l.private,
       COALESCE(lc.part, '')::text AS part,
       (lc.letter_id IS NOT NULL)::boolean AS has_parent_criterion,
       COALESCE(mp.confidentiality, 'public')::text AS confidentiality
FROM letter l
JOIN message m ON m.id = l.id
LEFT JOIN message_task mt ON mt.message_id = l.id
LEFT JOIN letter_criterion lc ON lc.letter_id = l.id
LEFT JOIN message_provenance mp ON mp.message_id = l.id
WHERE l.id = $1;

-- name: SubmitGetTaskIDByNumber :one
SELECT task_id::text AS task_id
FROM item
WHERE number = $1;

-- name: SubmitGetCurrentPartCriterion :one
SELECT p.plan_rev, pc.code, pc.revision, p.request_id
FROM current_plan p
JOIN part_criterion pc ON pc.task_id = p.task_id AND pc.plan_rev = p.plan_rev
WHERE p.task_id = $1
  AND pc.part = $2
  AND pc.code = pc.part;

-- name: SubmitInsertMessage :one
INSERT INTO message (account, thread_key, external_id)
VALUES (
    sqlc.arg(account)::text,
    COALESCE(NULLIF(sqlc.arg(thread_key)::text, ''), gen_random_uuid()::text),
    COALESCE(NULLIF(sqlc.arg(external_id)::text, ''), gen_random_uuid()::text)
)
RETURNING id;

-- name: SubmitInsertMessageTask :exec
INSERT INTO message_task (message_id, task_id)
VALUES ($1, $2);

-- name: SubmitInsertLetter :exec
INSERT INTO letter (id, sender, title, body, private, status)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: SubmitInsertReply :exec
INSERT INTO reply (letter_id, parent_id)
VALUES ($1, $2);
