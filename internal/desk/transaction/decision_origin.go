package transaction

import (
	"context"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func decisionOrigin(ctx context.Context, actor string) string {
	switch {
	case actor == AutonomyActorSystem || actor == AutonomyActorCoordinator:
		return authorshipDelegatedAuto
	case deskkit.PrincipalFromContext(ctx).IsAgent():
		return "agent_derived"
	default:
		return authorshipHumanDirect
	}
}

func (w Work) insertCriticalDecision(c Command, actor string) error {
	letterID, err := dbgen.New(w.Tx).CriticalInsertDecisionFromGate(w.Context, dbgen.CriticalInsertDecisionFromGateParams{
		ActorID:    actor,
		Verdict:    c.Verdict,
		Reason:     c.Body,
		LetterID:   c.ID,
		TaskID:     c.Task,
		PlanRev:    int32(c.Plan),
		Part:       c.Part,
		PageSha256: c.PageSHA256,
	})
	if err != nil {
		return err
	}
	_, err = w.Tx.Exec(w.Context,
		"INSERT INTO critical_decision_origin (letter_id, origin) VALUES ($1, $2)",
		letterID, decisionOrigin(w.Context, actor),
	)
	return err
}
