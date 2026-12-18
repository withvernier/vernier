ALTER TABLE task
	ADD COLUMN IF NOT EXISTS closed_status text,
	ADD COLUMN IF NOT EXISTS closed_reason text,
	ADD COLUMN IF NOT EXISTS superseded_by_task text,
	ADD COLUMN IF NOT EXISTS closed_at timestamptz;
CREATE OR REPLACE FUNCTION reject_task_edit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	IF TG_OP = 'UPDATE'
		AND OLD.closed_status IS NULL
		AND NEW.closed_status IN ('cancelled', 'superseded')
		AND NEW.id = OLD.id
		AND NEW.parent_id IS NOT DISTINCT FROM OLD.parent_id
		AND NEW.kind = OLD.kind
		AND NEW.title = OLD.title
		AND NEW.owner_id = OLD.owner_id
		AND NEW.proposal_id IS NOT DISTINCT FROM OLD.proposal_id
	THEN
		RETURN NEW;
	END IF;
	RAISE EXCEPTION 'append only';
END $$;
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON task
	FOR EACH ROW EXECUTE FUNCTION reject_task_edit();
