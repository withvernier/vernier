package deskkit

import (
	"context"
	"reflect"
)

// CommentPublisher abstracts external comment publication targets (such as Jira)
// behind a shared Desk boundary so core layers do not depend on a concrete client.
type CommentPublisher interface {
	BaseURL() string
	PostComment(ctx context.Context, issue, body string) (string, error)
}

// NormalizeCommentPublisher converts a nil interface or typed-nil implementation
// (for example (*jira.Client)(nil)) into an untyped nil CommentPublisher.
func NormalizeCommentPublisher(p CommentPublisher) CommentPublisher {
	if p == nil {
		return nil
	}
	v := reflect.ValueOf(p)
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		if v.IsNil() {
			return nil
		}
	}
	return p
}

// HasCommentPublisher reports whether p refers to a non-nil CommentPublisher.
func HasCommentPublisher(p CommentPublisher) bool {
	return NormalizeCommentPublisher(p) != nil
}
