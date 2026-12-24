CREATE TABLE critical_decision_origin (
    letter_id bigint PRIMARY KEY REFERENCES critical_decision(letter_id),
    origin text NOT NULL CHECK (origin IN (
        'machine_verified', 'human_direct', 'human_via_assistant',
        'delegated_auto', 'agent_derived', 'external_ai'
    ))
);

CREATE TRIGGER immutable BEFORE UPDATE OR DELETE ON critical_decision_origin
    FOR EACH ROW EXECUTE FUNCTION reject_edit();

-- Built-in A2 automation inserts through AutonomyInsertDecision, outside the
-- interactive verdict path. Record its origin in the same statement.
CREATE FUNCTION record_autopilot_decision_origin() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO decision_origin (request_id, origin)
    VALUES (NEW.request_id, 'delegated_auto');
    RETURN NEW;
END $$;

CREATE TRIGGER record_autopilot_decision_origin AFTER INSERT ON decision
    FOR EACH ROW WHEN (NEW.actor_id = 'system:green_autopilot')
    EXECUTE FUNCTION record_autopilot_decision_origin();
