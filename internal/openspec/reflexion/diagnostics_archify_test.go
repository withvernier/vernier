package reflexion

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
	"testing/fstest"

	"vernier/internal/openspec/core"
)

func TestReflexionConcentrationStarFanOut(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod":            {Data: []byte("module example.com/app\n\ngo 1.24\n")},
		"pkg/hub/hub.go":    {Data: []byte("package hub\nimport (\n\t_ \"example.com/app/pkg/s1\"\n\t_ \"example.com/app/pkg/s2\"\n\t_ \"example.com/app/pkg/s3\"\n\t_ \"example.com/app/pkg/s4\"\n\t_ \"example.com/app/pkg/s5\"\n)\n")},
		"pkg/s1/s1.go":      {Data: []byte("package s1\n")},
		"pkg/s2/s2.go":      {Data: []byte("package s2\n")},
		"pkg/s3/s3.go":      {Data: []byte("package s3\n")},
		"pkg/s4/s4.go":      {Data: []byte("package s4\n")},
		"pkg/s5/s5.go":      {Data: []byte("package s5\n")},
	}
	arch := core.Architecture{
		Components: []core.Component{
			{ID: "hub", Code: []string{"pkg/hub"}},
			{ID: "s1", Code: []string{"pkg/s1"}},
			{ID: "s2", Code: []string{"pkg/s2"}},
			{ID: "s3", Code: []string{"pkg/s3"}},
			{ID: "s4", Code: []string{"pkg/s4"}},
			{ID: "s5", Code: []string{"pkg/s5"}},
		},
		Relations: []core.Relation{
			{From: "hub", To: "s1", Via: "import"},
			{From: "hub", To: "s2", Via: "import"},
			{From: "hub", To: "s3", Via: "import"},
			{From: "hub", To: "s4", Via: "import"},
			{From: "hub", To: "s5", Via: "import"},
		},
	}

	rep, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS: %v", err)
	}
	if !rep.OK || len(rep.Divergences) != 0 || len(rep.Absences) != 0 {
		t.Fatalf("concentration must remain non-blocking: ok=%v div=%+v abs=%+v", rep.OK, rep.Divergences, rep.Absences)
	}
	if len(rep.StructuralDiagnostics) != 1 {
		t.Fatalf("expected 1 structural diagnostic, got %+v", rep.StructuralDiagnostics)
	}
	d := rep.StructuralDiagnostics[0]
	if d.Kind != "concentration" || d.Component != "hub" || d.FanOut != 5 || d.FanIn != 0 || d.Share != 1 {
		t.Fatalf("unexpected concentration diagnostic: %+v", d)
	}
	if len(d.Samples) != 5 {
		t.Fatalf("expected 5 samples, got %+v", d.Samples)
	}
}

func TestReflexionConcentrationStarFanInAndNoFalsePositiveOnChain(t *testing.T) {
	starFS := fstest.MapFS{
		"go.mod":           {Data: []byte("module example.com/app\n\ngo 1.24\n")},
		"pkg/core/core.go": {Data: []byte("package core\n")},
		"pkg/c1/c1.go":     {Data: []byte("package c1\nimport _ \"example.com/app/pkg/core\"\n")},
		"pkg/c2/c2.go":     {Data: []byte("package c2\nimport _ \"example.com/app/pkg/core\"\n")},
		"pkg/c3/c3.go":     {Data: []byte("package c3\nimport _ \"example.com/app/pkg/core\"\n")},
		"pkg/c4/c4.go":     {Data: []byte("package c4\nimport _ \"example.com/app/pkg/core\"\n")},
	}
	starArch := core.Architecture{
		Components: []core.Component{
			{ID: "core", Code: []string{"pkg/core"}},
			{ID: "c1", Code: []string{"pkg/c1"}},
			{ID: "c2", Code: []string{"pkg/c2"}},
			{ID: "c3", Code: []string{"pkg/c3"}},
			{ID: "c4", Code: []string{"pkg/c4"}},
		},
		Relations: []core.Relation{
			{From: "c1", To: "core", Via: "import"},
			{From: "c2", To: "core", Via: "import"},
			{From: "c3", To: "core", Via: "import"},
			{From: "c4", To: "core", Via: "import"},
		},
	}

	starRep, err := CheckReflexionFS(starFS, starArch)
	if err != nil {
		t.Fatalf("CheckReflexionFS(star): %v", err)
	}
	if !starRep.OK || len(starRep.StructuralDiagnostics) != 1 {
		t.Fatalf("expected OK with 1 concentration diagnostic, got ok=%v diags=%+v", starRep.OK, starRep.StructuralDiagnostics)
	}
	if d := starRep.StructuralDiagnostics[0]; d.Kind != "concentration" || d.Component != "core" || d.FanIn != 4 || d.FanOut != 0 || d.Share != 1 {
		t.Fatalf("unexpected fan-in concentration diagnostic: %+v", d)
	}

	chainFS := fstest.MapFS{
		"go.mod":     {Data: []byte("module example.com/app\n\ngo 1.24\n")},
		"pkg/a/a.go": {Data: []byte("package a\nimport _ \"example.com/app/pkg/b\"\n")},
		"pkg/b/b.go": {Data: []byte("package b\nimport _ \"example.com/app/pkg/c\"\n")},
		"pkg/c/c.go": {Data: []byte("package c\nimport _ \"example.com/app/pkg/d\"\n")},
		"pkg/d/d.go": {Data: []byte("package d\nimport _ \"example.com/app/pkg/e\"\n")},
		"pkg/e/e.go": {Data: []byte("package e\n")},
	}
	chainArch := core.Architecture{
		Components: []core.Component{
			{ID: "a", Code: []string{"pkg/a"}},
			{ID: "b", Code: []string{"pkg/b"}},
			{ID: "c", Code: []string{"pkg/c"}},
			{ID: "d", Code: []string{"pkg/d"}},
			{ID: "e", Code: []string{"pkg/e"}},
		},
		Relations: []core.Relation{
			{From: "a", To: "b", Via: "import"},
			{From: "b", To: "c", Via: "import"},
			{From: "c", To: "d", Via: "import"},
			{From: "d", To: "e", Via: "import"},
		},
	}

	chainRep, err := CheckReflexionFS(chainFS, chainArch)
	if err != nil {
		t.Fatalf("CheckReflexionFS(chain): %v", err)
	}
	if !chainRep.OK || len(chainRep.StructuralDiagnostics) != 0 {
		t.Fatalf("linear chain must not trigger concentration: ok=%v diags=%+v", chainRep.OK, chainRep.StructuralDiagnostics)
	}
}

func TestReflexionInternalLeakTSAndGo(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod": {Data: []byte("module example.com/app\n\ngo 1.24\n")},
		// Go billing component has root facade pkg/billing/billing.go and subpackage pkg/billing/store.
		"pkg/billing/billing.go":    {Data: []byte("package billing\n")},
		"pkg/billing/store/repo.go": {Data: []byte("package store\n")},
		// Clean Go consumer uses root facade.
		"pkg/clean/clean.go": {Data: []byte("package clean\nimport _ \"example.com/app/pkg/billing\"\n")},
		// Leaky Go consumer imports subpackage bypassing root facade.
		"pkg/leaky/leaky.go": {Data: []byte("package leaky\nimport _ \"example.com/app/pkg/billing/store\"\n")},

		// TS auth component exposes index.ts facade and private implementation details.
		"web/src/auth/index.ts":         {Data: []byte("export const login = () => true;\n")},
		"web/src/auth/internal/hash.ts": {Data: []byte("export const hash = (s: string) => s;\n")},
		"web/src/auth/token.ts":         {Data: []byte("export const token = () => 't';\n")},
		// Clean TS consumer imports public index.
		"web/src/home/page.ts": {Data: []byte("import { login } from '../auth';\nexport const ok = login();\n")},
		// Leaky TS consumer bypasses facade and imports private/internal module.
		"web/src/admin/page.ts": {Data: []byte("import { hash } from '../auth/internal/hash';\nimport { token } from '../auth/token';\nexport const v = hash(token());\n")},
	}
	arch := core.Architecture{
		Components: []core.Component{
			{ID: "billing", Code: []string{"pkg/billing"}},
			{ID: "clean", Code: []string{"pkg/clean"}},
			{ID: "leaky", Code: []string{"pkg/leaky"}},
			{ID: "auth", Code: []string{"web/src/auth"}},
			{ID: "home", Code: []string{"web/src/home"}},
			{ID: "admin", Code: []string{"web/src/admin"}},
		},
		Relations: []core.Relation{
			{From: "clean", To: "billing", Via: "import"},
			{From: "leaky", To: "billing", Via: "import"},
			{From: "home", To: "auth", Via: "import"},
			{From: "admin", To: "auth", Via: "import"},
		},
	}

	rep, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS: %v", err)
	}
	if !rep.OK || len(rep.Divergences) != 0 || len(rep.Absences) != 0 {
		t.Fatalf("internal_leak must be informational without breaking OK: ok=%v div=%+v abs=%+v", rep.OK, rep.Divergences, rep.Absences)
	}

	var leaks []StructuralDiagnostic
	for _, d := range rep.StructuralDiagnostics {
		if d.Kind == "internal_leak" {
			leaks = append(leaks, d)
		}
	}
	if len(leaks) != 2 {
		t.Fatalf("expected 2 internal_leak diagnostics (admin->auth and leaky->billing), got %+v", rep.StructuralDiagnostics)
	}

	if leaks[0].From != "admin" || leaks[0].To != "auth" {
		t.Fatalf("unexpected first leak: %+v", leaks[0])
	}
	wantAdminSamples := []string{
		"web/src/admin/page.ts -> web/src/auth/internal/hash.ts",
		"web/src/admin/page.ts -> web/src/auth/token.ts",
	}
	if !slices.Equal(leaks[0].Samples, wantAdminSamples) {
		t.Fatalf("admin->auth samples = %+v, want %+v", leaks[0].Samples, wantAdminSamples)
	}

	if leaks[1].From != "leaky" || leaks[1].To != "billing" {
		t.Fatalf("unexpected second leak: %+v", leaks[1])
	}
	wantGoSamples := []string{"pkg/leaky/leaky.go -> pkg/billing/store"}
	if !slices.Equal(leaks[1].Samples, wantGoSamples) {
		t.Fatalf("leaky->billing samples = %+v, want %+v", leaks[1].Samples, wantGoSamples)
	}
}

func TestReflexionStructuralDiagnosticsDeterministicOrdering(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod":                 {Data: []byte("module example.com/app\n\ngo 1.24\n")},
		"pkg/hub/hub.go":         {Data: []byte("package hub\nimport (\n\t_ \"example.com/app/pkg/a/internal/priv\"\n\t_ \"example.com/app/pkg/b\"\n\t_ \"example.com/app/pkg/c\"\n\t_ \"example.com/app/pkg/d\"\n)\n")},
		"pkg/a/internal/priv/p.go": {Data: []byte("package priv\n")},
		"pkg/b/b.go":             {Data: []byte("package b\nimport _ \"example.com/app/pkg/a/internal/priv\"\n")},
		"pkg/c/c.go":             {Data: []byte("package c\n")},
		"pkg/d/d.go":             {Data: []byte("package d\n")},
	}
	arch := core.Architecture{
		Components: []core.Component{
			{ID: "hub", Code: []string{"pkg/hub"}},
			{ID: "a", Code: []string{"pkg/a"}},
			{ID: "b", Code: []string{"pkg/b"}},
			{ID: "c", Code: []string{"pkg/c"}},
			{ID: "d", Code: []string{"pkg/d"}},
		},
		Relations: []core.Relation{
			{From: "hub", To: "a", Via: "import"},
			{From: "hub", To: "b", Via: "import"},
			{From: "hub", To: "c", Via: "import"},
			{From: "hub", To: "d", Via: "import"},
			{From: "b", To: "a", Via: "import"},
		},
	}

	var baseline []byte
	for i := range 10 {
		rep, err := CheckReflexionFS(fsys, arch)
		if err != nil {
			t.Fatalf("run %d: CheckReflexionFS: %v", i, err)
		}
		if !rep.OK {
			t.Fatalf("run %d: expected OK=true", i)
		}
		if len(rep.StructuralDiagnostics) != 3 {
			t.Fatalf("run %d: expected 3 structural diagnostics (1 concentration + 2 internal_leak), got %+v", i, rep.StructuralDiagnostics)
		}
		if rep.StructuralDiagnostics[0].Kind != "concentration" ||
			rep.StructuralDiagnostics[1].Kind != "internal_leak" || rep.StructuralDiagnostics[1].From != "b" ||
			rep.StructuralDiagnostics[2].Kind != "internal_leak" || rep.StructuralDiagnostics[2].From != "hub" {
			t.Fatalf("run %d: unexpected ordering: %+v", i, rep.StructuralDiagnostics)
		}
		raw, err := json.Marshal(rep)
		if err != nil {
			t.Fatalf("run %d: marshal: %v", i, err)
		}
		if i == 0 {
			baseline = raw
		} else if !bytes.Equal(baseline, raw) {
			t.Fatalf("run %d: non-deterministic report JSON:\nwant: %s\ngot:  %s", i, baseline, raw)
		}
	}
}

func TestReflexionHubAutonomyRiskNonBlocking(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod": {Data: []byte("module example.com/app\n\ngo 1.24\n")},
		"pkg/core/core.go": {Data: []byte(`package core
import (
	_ "example.com/app/pkg/d1"
	_ "example.com/app/pkg/d2"
	_ "example.com/app/pkg/d3"
	_ "example.com/app/pkg/d4"
)
`)},
		"pkg/c1/c1.go": {Data: []byte("package c1\nimport _ \"example.com/app/pkg/core\"\n")},
		"pkg/c2/c2.go": {Data: []byte("package c2\nimport _ \"example.com/app/pkg/core\"\n")},
		"pkg/c3/c3.go": {Data: []byte("package c3\nimport _ \"example.com/app/pkg/core\"\n")},
		"pkg/d1/d1.go": {Data: []byte("package d1\n")},
		"pkg/d2/d2.go": {Data: []byte("package d2\n")},
		"pkg/d3/d3.go": {Data: []byte("package d3\n")},
		"pkg/d4/d4.go": {Data: []byte("package d4\n")},
	}
	arch := core.Architecture{
		Components: []core.Component{
			{ID: "core", Code: []string{"pkg/core"}},
			{ID: "c1", Code: []string{"pkg/c1"}},
			{ID: "c2", Code: []string{"pkg/c2"}},
			{ID: "c3", Code: []string{"pkg/c3"}},
			{ID: "d1", Code: []string{"pkg/d1"}},
			{ID: "d2", Code: []string{"pkg/d2"}},
			{ID: "d3", Code: []string{"pkg/d3"}},
			{ID: "d4", Code: []string{"pkg/d4"}},
		},
		Relations: []core.Relation{
			{From: "c1", To: "core", Via: "import"},
			{From: "c2", To: "core", Via: "import"},
			{From: "c3", To: "core", Via: "import"},
			{From: "core", To: "d1", Via: "import"},
			{From: "core", To: "d2", Via: "import"},
			{From: "core", To: "d3", Via: "import"},
			{From: "core", To: "d4", Via: "import"},
		},
	}

	rep, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS: %v", err)
	}
	if !rep.OK || len(rep.Divergences) != 0 || len(rep.Absences) != 0 {
		t.Fatalf("hub_autonomy_risk must remain non-blocking: ok=%v div=%+v abs=%+v", rep.OK, rep.Divergences, rep.Absences)
	}

	var hubs []StructuralDiagnostic
	for _, d := range rep.StructuralDiagnostics {
		if d.Kind == "hub_autonomy_risk" {
			hubs = append(hubs, d)
		}
	}
	if len(hubs) != 1 {
		t.Fatalf("expected 1 hub_autonomy_risk diagnostic, got %+v", rep.StructuralDiagnostics)
	}
	h := hubs[0]
	if h.Component != "core" || h.FanIn != 3 || h.FanOut != 4 || h.Share != 1 {
		t.Fatalf("unexpected hub_autonomy_risk diagnostic: %+v", h)
	}
	if len(h.Samples) != maxReflexionSamples {
		t.Fatalf("expected %d samples, got %+v", maxReflexionSamples, h.Samples)
	}
}

func TestReflexionOverFragmentationDiagnostic(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod":          {Data: []byte("module example.com/app\n\ngo 1.24\n")},
		"pkg/f1/f1.go":    {Data: []byte("package f1\n")},
		"pkg/f2/f2.go":    {Data: []byte("package f2\n")},
		"pkg/f3/f3.go":    {Data: []byte("package f3\n")},
		"pkg/f4/f4.go":    {Data: []byte("package f4\n")},
		"pkg/w1/w1.go":    {Data: []byte("package w1\nimport _ \"example.com/app/pkg/dep1\"\n")},
		"pkg/w2/w2.go":    {Data: []byte("package w2\nimport _ \"example.com/app/pkg/dep2\"\n")},
		"pkg/w3/w3.go":    {Data: []byte("package w3\n")},
		"pkg/w4/w4.go":    {Data: []byte("package w4\n")},
		"pkg/dep1/d1.go":  {Data: []byte("package dep1\n")},
		"pkg/dep2/d2.go":  {Data: []byte("package dep2\n")},
	}
	arch := core.Architecture{
		Components: []core.Component{
			{ID: "frag", Code: []string{"pkg/f1", "pkg/f2", "pkg/f3", "pkg/f4"}},
			{ID: "wellconn", Code: []string{"pkg/w1", "pkg/w2", "pkg/w3", "pkg/w4"}},
			{ID: "dep1", Code: []string{"pkg/dep1"}},
			{ID: "dep2", Code: []string{"pkg/dep2"}},
		},
		Relations: []core.Relation{
			{From: "wellconn", To: "dep1", Via: "import"},
			{From: "wellconn", To: "dep2", Via: "import"},
		},
	}

	rep, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS: %v", err)
	}
	if !rep.OK || len(rep.Divergences) != 0 || len(rep.Absences) != 0 {
		t.Fatalf("over_fragmentation must remain non-blocking: ok=%v div=%+v abs=%+v", rep.OK, rep.Divergences, rep.Absences)
	}

	var frags []StructuralDiagnostic
	for _, d := range rep.StructuralDiagnostics {
		if d.Kind == "over_fragmentation" {
			frags = append(frags, d)
		}
	}
	if len(frags) != 1 {
		t.Fatalf("expected 1 over_fragmentation diagnostic (frag only), got %+v", rep.StructuralDiagnostics)
	}
	f := frags[0]
	wantSamples := []string{"pkg/f1", "pkg/f2", "pkg/f3", "pkg/f4"}
	if f.Component != "frag" || f.FanIn != 0 || f.FanOut != 0 || !slices.Equal(f.Samples, wantSamples) {
		t.Fatalf("unexpected over_fragmentation diagnostic: %+v", f)
	}
}
