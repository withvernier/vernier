-- VRN-1332 R1: Expression index on item (btrim(branch), btrim(repo)) for
-- plan preflight lookups (ListActiveBranchRequiredChecks / LoadMigrationReservations)
-- and fresh planner statistics for projection tables.

CREATE INDEX IF NOT EXISTS idx_item_btrim_branch_repo
    ON item (btrim(branch), btrim(repo));

ANALYZE item;
ANALYZE task_plan_head;
ANALYZE part_state_projection;
