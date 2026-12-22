package transaction

import (
	"context"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

// currentActorID returns the authenticated principal's actor ID or "local" in local mode.
func currentActorID(ctx context.Context) string {
	if id := strings.TrimSpace(deskkit.PrincipalFromContext(ctx).ActorID); id != "" {
		return id
	}
	return "local"
}

// currentActorDisplayName returns the human-readable actor name from context, if present.
func currentActorDisplayName(ctx context.Context) string {
	p := deskkit.PrincipalFromContext(ctx)
	if name := strings.TrimSpace(p.DisplayName); name != "" {
		return name
	}
	return strings.TrimSpace(p.ActorID)
}

// defaultReviewAssignee returns the review_request.reviewer sentinel accepted by validate_answer()
// for local mode, autopilot/chief, and active project admin/maintainer members.
func defaultReviewAssignee() string {
	return "local"
}

func (w Work) hasTaskAuthority(ownerID, reviewer string) (bool, error) {
	ownerID = strings.TrimSpace(ownerID)
	reviewer = strings.TrimSpace(reviewer)
	if ownerID == "" || reviewer == "" {
		return false, nil
	}
	if ownerID == "local" && (reviewer == "local" || reviewer == "*") {
		return true, nil
	}
	return dbgen.New(w.Tx).WorkHasTaskAuthority(w.Context, dbgen.WorkHasTaskAuthorityParams{
		OwnerID:  ownerID,
		Reviewer: reviewer,
	})
}
