ALTER TABLE coordinator_journal
    ADD COLUMN retrospective_project_id uuid,
    ADD COLUMN retrospective_repository_id uuid,
    ADD COLUMN retrospective_key text,
    ADD COLUMN retrospective_score integer,
    ADD COLUMN retrospective_observed_at timestamptz,
    ADD CONSTRAINT coordinator_journal_retrospective_identity CHECK (
        (retrospective_key IS NULL
            AND retrospective_project_id IS NULL AND retrospective_repository_id IS NULL
            AND retrospective_score IS NULL AND retrospective_observed_at IS NULL)
        OR
        (retrospective_key IS NOT NULL AND btrim(retrospective_key) <> ''
            AND retrospective_project_id IS NOT NULL AND retrospective_repository_id IS NOT NULL
            AND retrospective_score IS NOT NULL AND retrospective_score >= 0
            AND retrospective_observed_at IS NOT NULL
            AND kind = 'chronicle_note' AND author_role = 'chief'
            AND epistemic_class = 'agent_hypothesis' AND btrim(source_inputs_digest) <> '')
    ),
    ADD CONSTRAINT coordinator_journal_retrospective_key
        UNIQUE (retrospective_project_id, retrospective_repository_id, retrospective_key);

CREATE INDEX coordinator_journal_retrospective_rank_idx ON coordinator_journal (
    retrospective_project_id, retrospective_repository_id,
    retrospective_score DESC, retrospective_observed_at DESC, id
) WHERE retrospective_key IS NOT NULL;
