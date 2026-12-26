package deskkit

import (
	"context"
	"testing"
)

type stubCommentPublisher struct {
	baseURL string
	comment string
}

func (s *stubCommentPublisher) BaseURL() string { return s.baseURL }

func (s *stubCommentPublisher) PostComment(context.Context, string, string) (string, error) {
	return s.comment, nil
}

type valueCommentPublisher struct {
	baseURL string
	comment string
}

func (v valueCommentPublisher) BaseURL() string { return v.baseURL }

func (v valueCommentPublisher) PostComment(context.Context, string, string) (string, error) {
	return v.comment, nil
}

func TestNormalizeAndHasCommentPublisher(t *testing.T) {
	t.Run("nil interface", func(t *testing.T) {
		var p CommentPublisher
		if got := NormalizeCommentPublisher(p); got != nil {
			t.Fatalf("NormalizeCommentPublisher(nil) = %#v, want nil", got)
		}
		if HasCommentPublisher(p) {
			t.Fatal("HasCommentPublisher(nil) = true, want false")
		}
	})

	t.Run("typed nil pointer", func(t *testing.T) {
		var typedNil *stubCommentPublisher
		var p CommentPublisher = typedNil
		if p == nil {
			t.Fatal("precondition failed: expected non-nil interface holding typed nil")
		}
		if got := NormalizeCommentPublisher(p); got != nil {
			t.Fatalf("NormalizeCommentPublisher(typedNil) = %#v, want nil", got)
		}
		if HasCommentPublisher(p) {
			t.Fatal("HasCommentPublisher(typedNil) = true, want false")
		}
	})

	t.Run("real pointer implementation", func(t *testing.T) {
		impl := &stubCommentPublisher{baseURL: "https://jira.example.test", comment: "123"}
		got := NormalizeCommentPublisher(impl)
		if got == nil {
			t.Fatal("NormalizeCommentPublisher(impl) = nil, want non-nil")
		}
		if got.BaseURL() != "https://jira.example.test" {
			t.Fatalf("BaseURL() = %q, want %q", got.BaseURL(), "https://jira.example.test")
		}
		id, err := got.PostComment(t.Context(), "PROJ-1", "hello")
		if err != nil || id != "123" {
			t.Fatalf("PostComment() = (%q, %v), want (\"123\", nil)", id, err)
		}
		if !HasCommentPublisher(impl) {
			t.Fatal("HasCommentPublisher(impl) = false, want true")
		}
	})

	t.Run("non-nillable value implementation", func(t *testing.T) {
		impl := valueCommentPublisher{baseURL: "https://jira.value.test", comment: "456"}
		got := NormalizeCommentPublisher(impl)
		if got == nil || got.BaseURL() != "https://jira.value.test" {
			t.Fatalf("NormalizeCommentPublisher(value) = %#v, want value implementation", got)
		}
		if !HasCommentPublisher(impl) {
			t.Fatal("HasCommentPublisher(value) = false, want true")
		}
	})
}
