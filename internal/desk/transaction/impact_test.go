package transaction_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPlanMaterialImpact(t *testing.T) {
	a := featureProject(t, "")
	c := client{handler: a.Handler(testHost)}
	c.read(t)
	task := c.post(t, Command{Action: "create", Title: "Excel", Repo: "none"}, 200)
	plan := Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Monthly sheets"}, {Text: "Exact total"}}}
	approve := func() {
		t.Helper()
		c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	}
	accept := func(i int, key string) {
		t.Helper()
		c.post(t, Command{Action: "submit", Task: task, Part: key, Body: "Passed"}, 200)
		c.post(t, Command{Action: "approve", ID: c.Tasks[0].Parts[i].Request}, 200)
	}
	expect := func(first, second string) {
		t.Helper()
		p := c.Tasks[0].Parts
		if p[0].State != first || p[1].State != second {
			t.Fatalf("want %s, %s, got %+v", first, second, p)
		}
	}
	manifest := func(first, second bool) string {
		t.Helper()
		var ref, body string
		err := a.db.QueryRow(t.Context(), `select r.artifact_ref,s.body from review_request r
			join submission s on s.request_id=r.id where r.id=$1`, c.Tasks[0].Request).Scan(&ref, &body)
		var rows []struct{ Impact bool }
		if err != nil || json.Unmarshal([]byte(body), &rows) != nil || len(rows) != 2 || rows[0].Impact != first || rows[1].Impact != second {
			t.Fatalf("unexpected impact flags %s: %v", body, err)
		}
		return ref
	}
	c.post(t, plan, 200)
	manifest(false, false)
	approve()
	accept(0, "R1")
	accept(1, "R2")
	original := c.Tasks[0].Parts

	plan.Spec = "Include year in every sheet name"
	for _, invalid := range [][]string{{"R3"}, {"R01"}, {"R2", "R2"}, {"1"}} {
		plan.Impact = invalid
		c.post(t, plan, 400)
	}
	plan.Impact = nil
	c.post(t, plan, 200)
	broad := manifest(true, true)
	plan.Replace, plan.Impact = true, []string{"R1"}
	c.post(t, plan, 200)
	if manifest(true, false) == broad {
		t.Fatal("impact missing from plan digest")
	}
	approve()
	expect("stale", "accepted")
	if p := c.Tasks[0].Parts[1]; p.Version != original[1].Version || p.Request != original[1].Request {
		t.Fatal("superseded draft invalidated the independent result")
	}
	accept(0, "R1")
	plan.Replace, plan.Impact = false, nil
	c.post(t, plan, 200)
	manifest(false, false)
	approve()
	expect("accepted", "accepted")

	plan.Spec = "Include year and currency"
	c.post(t, plan, 200)
	manifest(true, true)
	approve()
	expect("stale", "stale")
	accept(0, "R1")
	accept(1, "R2")

	dir := filepath.Join(a.repos[a.project].Path, "output", "pdf")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("%PDF-1.7 "+contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.pdf", "old")
	write("b.pdf", "other")
	plan.PDF, plan.Impact = []string{"a.pdf", "b.pdf"}, []string{"R2"}
	c.post(t, plan, 200)
	approve()
	expect("accepted", "stale")
	accept(1, "R2")
	plan.PDF, plan.Impact = []string{"b.pdf", "a.pdf"}, nil
	c.post(t, plan, 200)
	manifest(false, false)
	approve()
	expect("accepted", "accepted")
	write("a.pdf", "new")
	plan.Impact = []string{"R2"}
	c.post(t, plan, 200)
	manifest(false, true)
	approve()
	expect("accepted", "stale")
	accept(1, "R2")
	plan.PDF = nil
	plan.Rows[0].Text = "Monthly sheets and a summary"
	c.post(t, plan, 200)
	manifest(false, true)
	approve()
	expect("stale", "stale")
}
