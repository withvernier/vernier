package desk

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/transaction"
)

type listHunkNotesInput struct {
	ID        string `path:"id" doc:"Task UUID, key, or number"`
	Part      string `query:"part" required:"false" doc:"Optional plan part filter (e.g. R1)"`
	RequestID int64  `query:"request_id" required:"false" minimum:"0" doc:"Optional review_request ID filter"`
	Status    string `query:"status" required:"false" enum:"active,resolved,promoted" doc:"Optional note status filter"`
}

type listHunkNotesOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         transaction.OperatorHunkNotesListResponse
}

type createHunkNoteInput struct {
	ID   string                                  `path:"id" doc:"Task UUID, key, or number"`
	Body transaction.CreateOperatorHunkNoteInput `body:""`
}

type hunkNoteOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         transaction.OperatorHunkNote
}

type updateHunkNoteInput struct {
	ID     string                                  `path:"id" doc:"Task UUID, key, or number"`
	NoteID int64                                   `path:"note_id" minimum:"1" doc:"Operator hunk note ID"`
	Body   transaction.UpdateOperatorHunkNoteInput `body:""`
}

type deleteHunkNoteInput struct {
	ID     string `path:"id" doc:"Task UUID, key, or number"`
	NoteID int64  `path:"note_id" minimum:"1" doc:"Operator hunk note ID"`
}

type deleteHunkNoteOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         transaction.DeleteOperatorHunkNoteResponse
}

type promoteHunkNoteInput struct {
	ID     string                                   `path:"id" doc:"Task UUID, key, or number"`
	NoteID int64                                    `path:"note_id" minimum:"1" doc:"Operator hunk note ID"`
	Body   transaction.PromoteOperatorHunkNoteInput `body:""`
}

type promoteHunkNoteOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         transaction.PromoteOperatorHunkNoteResponse
}

var hunkNoteMutationErrors = []int{
	http.StatusBadRequest,
	http.StatusUnauthorized,
	http.StatusForbidden,
	http.StatusNotFound,
	http.StatusConflict,
	http.StatusUnprocessableEntity,
	http.StatusInternalServerError,
}

func requirePrivateHunkNotesPrincipal(ctx context.Context) error {
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		return huma.Error403Forbidden("Доступ к приватным заметкам ограничен ролями проекта.")
	}
	return nil
}

func registerHunkNotesAPI(a *App, api huma.API) {
	registerHunkNotesReadCreateAPI(a, api)
	registerHunkNotesItemAPI(a, api)
}

func registerHunkNotesReadCreateAPI(a *App, api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "list-task-hunk-notes",
		Method:      http.MethodGet,
		Path:        "/api/tasks/{id}/hunk-notes",
		Tags:        []string{"Work"},
		Summary:     "List private operator hunk notes and team review threads for a task (ADR-0062, ADR-0063)",
		Errors: []int{
			http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
			http.StatusNotFound, http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *listHunkNotesInput) (*listHunkNotesOutput, error) {
		if err := requirePrivateHunkNotesPrincipal(ctx); err != nil {
			return nil, err
		}
		var reqID *int64
		if in.RequestID > 0 {
			v := in.RequestID
			reqID = &v
		}
		resp, err := a.transactions().ListOperatorHunkNotes(ctx, transaction.ListOperatorHunkNotesInput{
			TaskRef: in.ID, Part: in.Part, RequestID: reqID, Status: in.Status,
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &listHunkNotesOutput{CacheControl: "no-store", Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "create-task-hunk-note",
		Method:       http.MethodPost,
		Path:         "/api/tasks/{id}/hunk-notes",
		Tags:         []string{"Work"},
		Summary:      "Create a private operator hunk note or reply in a team review thread (ADR-0062, ADR-0063)",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors:       hunkNoteMutationErrors,
	}, func(ctx context.Context, in *createHunkNoteInput) (*hunkNoteOutput, error) {
		if err := requirePrivateHunkNotesPrincipal(ctx); err != nil {
			return nil, err
		}
		req := in.Body
		req.TaskRef = in.ID
		note, err := a.transactions().CreateOperatorHunkNote(ctx, req)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &hunkNoteOutput{CacheControl: "no-store", Body: note}, nil
	})
}

func registerHunkNotesItemAPI(a *App, api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "update-task-hunk-note",
		Method:       http.MethodPatch,
		Path:         "/api/tasks/{id}/hunk-notes/{note_id}",
		Tags:         []string{"Work"},
		Summary:      "Update body or active/resolved status of a private operator hunk note",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors:       hunkNoteMutationErrors,
	}, func(ctx context.Context, in *updateHunkNoteInput) (*hunkNoteOutput, error) {
		if err := requirePrivateHunkNotesPrincipal(ctx); err != nil {
			return nil, err
		}
		req := in.Body
		req.TaskRef, req.NoteID = in.ID, in.NoteID
		note, err := a.transactions().UpdateOperatorHunkNote(ctx, req)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &hunkNoteOutput{CacheControl: "no-store", Body: note}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-task-hunk-note",
		Method:      http.MethodDelete,
		Path:        "/api/tasks/{id}/hunk-notes/{note_id}",
		Tags:        []string{"Work"},
		Summary:     "Delete a private operator hunk note and cascade its thread replies",
		Errors: []int{
			http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
			http.StatusNotFound, http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *deleteHunkNoteInput) (*deleteHunkNoteOutput, error) {
		if err := requirePrivateHunkNotesPrincipal(ctx); err != nil {
			return nil, err
		}
		resp, err := a.transactions().DeleteOperatorHunkNote(ctx, in.ID, in.NoteID)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &deleteHunkNoteOutput{CacheControl: "no-store", Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "promote-task-hunk-note",
		Method:       http.MethodPost,
		Path:         "/api/tasks/{id}/hunk-notes/{note_id}/promote",
		Tags:         []string{"Work"},
		Summary:      "Explicitly promote a private hunk note into an immutable review_diff_comment",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors:       hunkNoteMutationErrors,
	}, func(ctx context.Context, in *promoteHunkNoteInput) (*promoteHunkNoteOutput, error) {
		if err := requirePrivateHunkNotesPrincipal(ctx); err != nil {
			return nil, err
		}
		req := in.Body
		req.TaskRef, req.NoteID = in.ID, in.NoteID
		resp, err := a.transactions().PromoteOperatorHunkNote(ctx, req)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &promoteHunkNoteOutput{CacheControl: "no-store", Body: resp}, nil
	})
}
