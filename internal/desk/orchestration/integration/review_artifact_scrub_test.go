package integration_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"vernier/internal/desk/artifacts"
	"vernier/internal/desk/mergediag"
	"vernier/internal/desk/orchestration/integration"
)

func TestReviewArtifactScrubFailureStopsBeforeStorage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		in   artifacts.Input
	}{
		{"log", artifacts.Input{ApplyMergeLimits: integration.LimitMergeArtifact, MediaType: "text/plain", Data: []byte("private log")}},
		// Whitespace passes the body scrub unchanged, so only the caption can fail.
		{"merge caption", artifacts.Input{ApplyMergeLimits: integration.LimitMergeArtifact, MediaType: "text/plain", Data: []byte(" \n"), Caption: "private caption"}},
		{"image caption", artifacts.Input{MediaType: "image/png", Data: makeValidPNG(t, 2, 2), Caption: "private caption"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.in.Scrubbed(ctx)
			if !errors.Is(err, context.Canceled) || got.Data != nil || got.Caption != "" {
				t.Fatal("failed scrub must discard both fields and preserve the error")
			}
			// Deliberately omit the database. Reaching BeginFunc here would be a bug.
			var app App
			dto, status, msg := reviewArtifacts(&app).Persist(ctx, tc.in)
			if status != http.StatusInternalServerError || msg != internalAPIErrorMessage || dto != (artifacts.Record{}) {
				t.Fatal("failed scrub must return only the generic error")
			}
		})
	}
}

func TestReviewArtifactMergeLimitsAfterScrub(t *testing.T) {
	// Short values grow when replaced by a redaction tag, pushing data over
	// the merge limits even though the original text fits.
	const field = "password=x"
	in := artifacts.Input{
		ApplyMergeLimits: integration.LimitMergeArtifact, GroupKey: l4ArtifactGroupKey, MediaType: "text/plain",
		Data:    []byte(strings.Repeat("a", mergediag.MaxLogBytes-len(field)-1) + " " + field),
		Caption: strings.Repeat("я", artifacts.MaxCaptionRunes-len(field)-1) + " " + field,
	}
	got, err := in.Scrubbed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Data) > mergediag.MaxLogBytes || !bytes.HasSuffix(got.Data, []byte("... [truncated]")) || !utf8.Valid(got.Data) {
		t.Fatal("merge log must be capped again after scrubbing")
	}
	if utf8.RuneCountInString(got.Caption) != artifacts.MaxCaptionRunes || !strings.HasSuffix(got.Caption, "...") || strings.Contains(got.Caption, field) {
		t.Fatal("merge caption must be scrubbed and capped in runes")
	}
	in.ApplyMergeLimits = nil
	got, err = in.Scrubbed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Data) <= mergediag.MaxLogBytes || bytes.Contains(got.Data, []byte(field)) {
		t.Fatal("an upload with the same group key must be scrubbed without the merge log cap")
	}
}

func TestReviewArtifactImageCaptionOnly(t *testing.T) {
	raw := makeValidPNG(t, 3, 3)
	in := artifacts.Input{MediaType: "image/png", Data: raw, Caption: "sample user@example.org"}
	got, err := in.Scrubbed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.Caption != "sample [REDACTED:email]" || !bytes.Equal(got.Data, raw) {
		t.Fatal("only the caption should change for an image")
	}
}
