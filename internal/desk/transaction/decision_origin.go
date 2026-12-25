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
	q := dbgen.New(w.Tx)
	letterID, err := q.CriticalInsertDecisionFromGate(w.Context, dbgen.CriticalInsertDecisionFromGateParams{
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
	return q.InsertCriticalDecisionOrigin(w.Context, dbgen.InsertCriticalDecisionOriginParams{
		LetterID: letterID,
		Origin:   decisionOrigin(w.Context, actor),
	})
}
