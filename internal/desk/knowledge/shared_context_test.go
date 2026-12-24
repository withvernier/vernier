package knowledge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/rag"
)

func TestSharedContextContract(t *testing.T) {
	agent := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleAgent})
	query := SharedContextQuery{ProjectID: "project", Scope: SharedContextWorker, Limit: 1}
	entry := SharedContextEntry{SharedContextRecord: sharedContextTestRecord(), Kind: SharedContextEpisode}
	if !query.CanReadEntry(agent, entry) {
		t.Fatal("agent could not recall an active public episode")
	}
	entry.Status = SharedContextStaleInput
	if query.CanReadEntry(agent, entry) {
		t.Fatal("stale episode remained visible")
	}

	t.Run("recall visibility", testSharedContextRecall)
	t.Run("write provenance", testSharedContextWrite)
	t.Run("pinned version and budget", testPinnedBriefVersionAndBudget)
}

func testSharedContextRecall(t *testing.T) {
	operator := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
	agent := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleAgent})
	connector := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleConnector})
	member := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator, ProjectRole: deskkit.ProjectRoleMember})
	maintainer := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator, ProjectRole: deskkit.ProjectRoleMaintainer})
	query := SharedContextQuery{ProjectID: "project", Scope: SharedContextWorker, Limit: 2}
	brief := PinnedBrief{SharedContextRecord: sharedContextTestRecord(), Revision: 1, Body: "Project rules"}
	makePrivate := func(b *PinnedBrief) { b.Provenance.Confidentiality = rag.ConfidentialityPrivate }
	for _, tt := range []struct {
		name   string
		ctx    context.Context
		change func(*PinnedBrief)
		want   bool
	}{
		{name: "worker sees global", ctx: agent, want: true},
		{name: "worker sees own slice", ctx: agent, change: func(b *PinnedBrief) { b.Scope = SharedContextWorker }, want: true},
		{name: "worker cannot see plan slice", ctx: agent, change: func(b *PinnedBrief) { b.Scope = SharedContextPlan }},
		{name: "worker cannot see chief slice", ctx: agent, change: func(b *PinnedBrief) { b.Scope = SharedContextChief }},
		{name: "operator is scoped to the requested project", ctx: operator, change: func(b *PinnedBrief) { b.ProjectID = "other" }},
		{name: "agent cannot see private briefs", ctx: agent, change: makePrivate},
		{name: "project member sees public briefs", ctx: member, want: true},
		{name: "project member cannot see private briefs", ctx: member, change: makePrivate},
		{name: "local operator sees private briefs", ctx: operator, change: makePrivate, want: true},
		{name: "project maintainer sees private briefs", ctx: maintainer, change: makePrivate, want: true},
		{name: "missing confidentiality fails closed", ctx: operator, change: func(b *PinnedBrief) { b.Provenance.Confidentiality = "" }},
		{name: "missing integrity fails closed", ctx: operator, change: func(b *PinnedBrief) { b.Provenance.TrustLevel = "" }},
		{name: "endorsed label is visible", ctx: agent, change: func(b *PinnedBrief) { b.Provenance.TrustLevel = rag.TrustEndorsed }, want: true},
		{name: "stale dependency excluded", ctx: operator, change: func(b *PinnedBrief) { b.Status = SharedContextStaleInput }},
		{name: "superseded excluded", ctx: operator, change: func(b *PinnedBrief) { b.Status = SharedContextSuperseded }},
		{name: "invalidated excluded", ctx: operator, change: func(b *PinnedBrief) { b.Status = SharedContextInvalidated }},
		{name: "closed validity excluded", ctx: operator, change: func(b *PinnedBrief) {
			now := time.Now()
			b.ValidTo = &now
		}},
		{name: "connector denied", ctx: connector},
		{name: "anonymous denied", ctx: t.Context()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			candidate := brief
			if tt.change != nil {
				tt.change(&candidate)
			}
			if got := query.CanReadBrief(tt.ctx, candidate); got != tt.want {
				t.Fatalf("CanReadBrief = %v, want %v", got, tt.want)
			}
		})
	}

	entry := SharedContextEntry{SharedContextRecord: sharedContextTestRecord(), Kind: SharedContextUntrustedObservation}
	entry.Provenance.TrustLevel = rag.TrustUntrustedExternal
	entry.Provenance.Endorsed = true
	if query.CanReadEntry(operator, entry) || query.CanReadEntry(agent, entry) {
		t.Fatal("legacy Endorsed flag bypassed the quarantine")
	}
	query.IncludeUntrustedObservations = true
	if !query.CanReadEntry(operator, entry) || !query.CanReadEntry(agent, entry) {
		t.Fatal("explicit data recall excluded a public quarantined observation")
	}
	brief.Provenance = entry.Provenance
	if query.CanReadBrief(operator, brief) {
		t.Fatal("data recall exposed an external brief")
	}
	entry.Provenance.Confidentiality = rag.ConfidentialityPrivate
	if query.CanReadEntry(agent, entry) || !query.CanReadEntry(operator, entry) {
		t.Fatal("quarantine access bypassed confidentiality")
	}
	entry.Kind = SharedContextEpisode
	if query.CanReadEntry(operator, entry) {
		t.Fatal("external record escaped the quarantine through an ordinary entry kind")
	}

	brief.SharedContextRecord = sharedContextTestRecord()
	brief.DerivedFrom = []SharedContextInput{{SharedContextAnchor: entry.Anchor, Provenance: entry.Provenance}}
	if query.CanReadBrief(maintainer, brief) {
		t.Fatal("recall exposed a trusted brief derived from a private external input")
	}
}

func testSharedContextWrite(t *testing.T) {
	operator := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
	agent := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleAgent})
	viewer := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator, ProjectRole: deskkit.ProjectRoleViewer})
	record := sharedContextTestRecord()
	trusted := record.Provenance
	external := trusted
	external.TrustLevel = rag.TrustUntrustedExternal
	external.Endorsed = true
	private := trusted
	private.Confidentiality = rag.ConfidentialityPrivate
	endorsed := trusted
	endorsed.TrustLevel = rag.TrustEndorsed

	for _, tt := range []struct {
		name    string
		ctx     context.Context
		session rag.Provenance
		dest    rag.Provenance
		input   *rag.Provenance
		kind    SharedContextEntryKind
		wantErr error
	}{
		{name: "operator pins trusted brief", ctx: operator, session: trusted, dest: trusted},
		{name: "operator pins endorsed brief", ctx: operator, session: endorsed, dest: endorsed},
		{name: "agent cannot pin", ctx: agent, session: trusted, dest: trusted, wantErr: ErrSharedContextAccess},
		{name: "viewer cannot pin", ctx: viewer, session: trusted, dest: trusted, wantErr: ErrSharedContextAccess},
		{name: "tainted session cannot pin trusted brief", ctx: operator, session: external, dest: trusted, wantErr: rag.ErrProvenanceDenied},
		{name: "tainted session cannot pin endorsed brief", ctx: operator, session: external, dest: endorsed, wantErr: rag.ErrProvenanceDenied},
		{name: "external brief cannot be pinned", ctx: operator, session: external, dest: external, wantErr: rag.ErrProvenanceDenied},
		{name: "external dependency blocks trusted brief", ctx: operator, session: trusted, dest: trusted, input: &external, wantErr: rag.ErrProvenanceDenied},
		{name: "endorsed dependency sets integrity ceiling", ctx: operator, session: trusted, dest: trusted, input: &endorsed, wantErr: rag.ErrProvenanceDenied},
		{name: "private dependency cannot become public", ctx: operator, session: trusted, dest: trusted, input: &private, wantErr: rag.ErrProvenanceDenied},
		{name: "private session cannot write public brief", ctx: operator, session: private, dest: trusted, wantErr: rag.ErrProvenanceDenied},
		{name: "private dependency can remain private", ctx: operator, session: trusted, dest: private, input: &private},
		{name: "missing session labels fail closed", ctx: operator, dest: trusted, wantErr: rag.ErrProvenanceDenied},
		{name: "agent appends episode", ctx: agent, session: trusted, dest: trusted, kind: SharedContextEpisode},
		{name: "agent appends quarantined observation", ctx: agent, session: external, dest: external, kind: SharedContextUntrustedObservation},
		{name: "external record cannot enter ordinary observations", ctx: agent, session: external, dest: external, kind: SharedContextObservation, wantErr: rag.ErrProvenanceDenied},
		{name: "tainted session cannot label an episode trusted", ctx: agent, session: external, dest: trusted, kind: SharedContextEpisode, wantErr: rag.ErrProvenanceDenied},
	} {
		t.Run(tt.name, func(t *testing.T) {
			destination := record
			destination.Provenance = tt.dest
			if tt.input != nil {
				destination.DerivedFrom = []SharedContextInput{{
					SharedContextAnchor: SharedContextAnchor{SourceURI: "rag://project/source", Revision: "1", ContentSHA256: strings.Repeat("b", 64)},
					Provenance:          *tt.input,
				}}
			}
			write := SharedContextWrite{SessionProvenance: tt.session}
			if tt.kind == "" {
				write.Brief = &PinnedBrief{SharedContextRecord: destination, Revision: 1, Body: "Project rules"}
			} else {
				write.Entry = &SharedContextEntry{SharedContextRecord: destination, Kind: tt.kind, Body: "An observation"}
			}
			if err := write.Validate(tt.ctx); !errors.Is(err, tt.wantErr) {
				t.Fatalf("Validate = %v, want %v", err, tt.wantErr)
			}
		})
	}

	entry := SharedContextEntry{SharedContextRecord: record, Kind: SharedContextEpisode, Body: "Episode"}
	brief := PinnedBrief{SharedContextRecord: record, Revision: 1, Body: "Project rules"}
	for _, write := range []SharedContextWrite{
		{SessionProvenance: trusted},
		{SessionProvenance: trusted, Brief: &brief, Entry: &entry},
	} {
		if err := write.Validate(operator); err == nil {
			t.Fatal("accepted write without exactly one destination")
		}
	}
}

func testPinnedBriefVersionAndBudget(t *testing.T) {
	operator := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
	record := sharedContextTestRecord()
	for _, tt := range []struct {
		name     string
		body     string
		revision int64
		wantOK   bool
	}{
		{name: "new brief at line limit", body: strings.Repeat("rule\n", 200), revision: 1, wantOK: true},
		{name: "next revision", body: "Updated rules", revision: 2, wantOK: true},
		{name: "missing revision", body: "Rules"},
		{name: "blank brief", body: "\n ", revision: 1},
		{name: "too many lines", body: strings.Repeat("rule\n", 201), revision: 1},
		{name: "oversized single line", body: strings.Repeat("a", 6001), revision: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			write := SharedContextWrite{
				Brief:             &PinnedBrief{SharedContextRecord: record, Revision: tt.revision, Body: tt.body},
				SessionProvenance: record.Provenance,
			}
			if err := write.Validate(operator); (err == nil) != tt.wantOK {
				t.Fatalf("Validate = %v, want valid = %v", err, tt.wantOK)
			}
		})
	}
}

func sharedContextTestRecord() SharedContextRecord {
	return SharedContextRecord{
		ProjectID: "project",
		Scope:     SharedContextGlobal,
		Anchor:    SharedContextAnchor{SourceURI: "desk://project/brief", Revision: "1", ContentSHA256: strings.Repeat("a", 64)},
		Status:    SharedContextActive,
		Provenance: rag.Provenance{
			TrustLevel:      rag.TrustTrustedLocal,
			Confidentiality: rag.ConfidentialityPublic,
		},
	}
}
