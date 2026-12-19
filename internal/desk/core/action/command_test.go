package action

import (
	"testing"

	"vernier/internal/openspec"
)

func TestPrepareRejectsUnrelatedFields(t *testing.T) {
	for _, c := range []Command{
		{OpenSpec: &openspec.Bundle{}},
		{Evidence: []openspec.ScenarioEvidence{{}}},
		{DiffComments: []DiffCommentInput{{}}},
		{Impacts: []QuestionImpact{{}}},
		{RecommendedOption: "option"},
		{RecommendReason: "why"},
	} {
		c.Action = "start"
		if err := c.Prepare(); err == nil {
			t.Errorf("accepted unrelated fields in %+v", c)
		}
	}
}

func TestPrepareNormalizesOnlyTextAndSHA(t *testing.T) {
	c := Command{Action: "ask", Title: "  title ", Body: "\nbody ", SHA: " sha ", RecommendedOption: " option "}
	if err := c.Prepare(); err != nil {
		t.Fatal(err)
	}
	if c.Title != "title" || c.Body != "body" || c.SHA != "sha" || c.RecommendedOption != " option " {
		t.Fatalf("unexpected normalized command: %+v", c)
	}
}
