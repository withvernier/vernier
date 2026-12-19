package desk

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"vernier/internal/desk/mergediag"
)

func TestReviewArtifactScrubFailureStopsBeforeStorage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		in   validatedArtifactInput
	}{
		{"log", validatedArtifactInput{mergeLog: true, mediaType: "text/plain", data: []byte("private log")}},
		// Whitespace passes the body scrub unchanged, so only the caption can fail.
		{"merge caption", validatedArtifactInput{mergeLog: true, mediaType: "text/plain", data: []byte(" \n"), caption: "private caption"}},
		{"image caption", validatedArtifactInput{mediaType: "image/png", data: makeValidPNG(t, 2, 2), caption: "private caption"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.in.scrubbed(ctx)
			if !errors.Is(err, context.Canceled) || got.data != nil || got.caption != "" {
				t.Fatal("failed scrub must discard both fields and preserve the error")
			}
			// Deliberately omit the database. Reaching BeginFunc here would be a bug.
			var app App
			dto, status, msg := app.persistReviewArtifact(ctx, tc.in)
			if status != http.StatusInternalServerError || msg != internalAPIErrorMessage || dto != (reviewArtifactDTO{}) {
				t.Fatal("failed scrub must return only the generic error")
			}
		})
	}
}

func TestReviewArtifactMergeLimitsAfterScrub(t *testing.T) {
	// Short values grow when replaced by a redaction tag, pushing data over
	// the merge limits even though the original text fits.
	const field = "password=x"
	in := validatedArtifactInput{
		mergeLog: true, groupKey: l4ArtifactGroupKey, mediaType: "text/plain",
		data:    []byte(strings.Repeat("a", mergediag.MaxLogBytes-len(field)-1) + " " + field),
		caption: strings.Repeat("я", reviewArtifactMaxCaptionRunes-len(field)-1) + " " + field,
	}
	got, err := in.scrubbed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.data) > mergediag.MaxLogBytes || !bytes.HasSuffix(got.data, []byte("... [truncated]")) || !utf8.Valid(got.data) {
		t.Fatal("merge log must be capped again after scrubbing")
	}
	if utf8.RuneCountInString(got.caption) != reviewArtifactMaxCaptionRunes || !strings.HasSuffix(got.caption, "...") || strings.Contains(got.caption, field) {
		t.Fatal("merge caption must be scrubbed and capped in runes")
	}
	in.mergeLog = false
	got, err = in.scrubbed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.data) <= mergediag.MaxLogBytes || bytes.Contains(got.data, []byte(field)) {
		t.Fatal("an upload with the same group key must be scrubbed without the merge log cap")
	}
}

func TestReviewArtifactImageCaptionOnly(t *testing.T) {
	raw := makeValidPNG(t, 3, 3)
	in := validatedArtifactInput{mediaType: "image/png", data: raw, caption: "sample user@example.org"}
	got, err := in.scrubbed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.caption != "sample [REDACTED:email]" || !bytes.Equal(got.data, raw) {
		t.Fatal("only the caption should change for an image")
	}
}
