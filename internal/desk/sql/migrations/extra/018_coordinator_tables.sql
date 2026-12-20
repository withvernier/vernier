CREATE TABLE IF NOT EXISTS coordinator_settings (
	id integer PRIMARY KEY CHECK (id = 1),
	mode text NOT NULL DEFAULT 'suggest' CHECK (mode IN ('suggest', 'armed', 'paused')),
	max_parallel integer NOT NULL DEFAULT 2 CHECK (max_parallel >= 1 AND max_parallel <= 32),
	wave_budget integer NOT NULL DEFAULT 6 CHECK (wave_budget >= 1 AND wave_budget <= 100),
	wave_used integer NOT NULL DEFAULT 0 CHECK (wave_used >= 0),
	default_profile text NOT NULL DEFAULT '',
	pause_reason text NOT NULL DEFAULT '',
	paused_by_breaker boolean NOT NULL DEFAULT false,
	updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO coordinator_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS coordinator_dispatch (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	task_id uuid REFERENCES task(id),
	task_key text NOT NULL CHECK (btrim(task_key) <> ''),
	task_title text NOT NULL DEFAULT '',
	part_key text NOT NULL CHECK (btrim(part_key) <> ''),
	plan_version bigint NOT NULL DEFAULT 1,
	repo text NOT NULL DEFAULT '',
	priority integer NOT NULL DEFAULT 1,
	profile_id text NOT NULL DEFAULT '',
	holder text NOT NULL DEFAULT '',
	status text NOT NULL DEFAULT 'pending_confirm' CHECK (status IN (
		'pending_confirm', 'queued', 'running', 'stalled',
		'completed', 'failed', 'stopped', 'skipped'
	)),
	base_ref text NOT NULL DEFAULT '',
	stack_base_part text NOT NULL DEFAULT '',
	stack_base_branch text NOT NULL DEFAULT '',
	stack_base_sha text NOT NULL DEFAULT '',
	work_run_id bigint NOT NULL DEFAULT 0,
	branch text NOT NULL DEFAULT '',
	worktree_path text NOT NULL DEFAULT '',
	pid integer NOT NULL DEFAULT 0,
	pgid integer NOT NULL DEFAULT 0,
	exit_code integer,
	log_path text NOT NULL DEFAULT '',
	error_message text NOT NULL DEFAULT '',
	trigger_event text NOT NULL DEFAULT '',
	trigger_rev bigint NOT NULL DEFAULT 0,
	paths jsonb NOT NULL DEFAULT '[]'::jsonb,
	created_at timestamptz NOT NULL DEFAULT now(),
	started_at timestamptz,
	last_activity_at timestamptz,
	ended_at timestamptz,
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS coordinator_dispatch_status_idx
	ON coordinator_dispatch(status, priority, id);

CREATE INDEX IF NOT EXISTS coordinator_dispatch_task_part_idx
	ON coordinator_dispatch(task_key, part_key, status);

CREATE UNIQUE INDEX IF NOT EXISTS coordinator_dispatch_active_uniq
	ON coordinator_dispatch(task_key, part_key)
	WHERE status IN ('pending_confirm', 'queued', 'running', 'stalled');
