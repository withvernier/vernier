package runtime

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
)

// HunkNotesListQuery holds validated query parameters for listing private hunk notes.
type HunkNotesListQuery struct {
	TaskRef   string
	Part      string
	RequestID *int64
	Status    string
}

// HunkNotesHandlers binds storage/domain operations for the private operator hunk notes API
// without coupling package runtime to package transaction.
type HunkNotesHandlers[ListResp, CreateBody, Note, UpdateBody, DeleteResp, PromoteBody, PromoteResp any] struct {
	List    func(ctx context.Context, q HunkNotesListQuery) (ListResp, error)
	Create  func(ctx context.Context, taskRef string, body CreateBody) (Note, error)
	Update  func(ctx context.Context, taskRef string, noteID int64, body UpdateBody) (Note, error)
	Delete  func(ctx context.Context, taskRef string, noteID int64) (DeleteResp, error)
	Promote func(ctx context.Context, taskRef string, noteID int64, body PromoteBody) (PromoteResp, error)
}

type listHunkNotesInput struct {
	ID        string `path:"id" doc:"Task UUID, key, or number"`
	Part      string `query:"part" required:"false" doc:"Optional plan part filter (e.g. R1)"`
	RequestID int64  `query:"request_id" required:"false" minimum:"0" doc:"Optional review_request ID filter"`
	Status    string `query:"status" required:"false" enum:"active,resolved,promoted" doc:"Optional note status filter"`
}

type hunkNotesOutput[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         T
}

type createHunkNoteInput[CreateBody any] struct {
	ID   string     `path:"id" doc:"Task UUID, key, or number"`
	Body CreateBody `body:""`
}

type updateHunkNoteInput[UpdateBody any] struct {
	ID     string     `path:"id" doc:"Task UUID, key, or number"`
	NoteID int64      `path:"note_id" minimum:"1" doc:"Operator hunk note ID"`
	Body   UpdateBody `body:""`
}

type deleteHunkNoteInput struct {
	ID     string `path:"id" doc:"Task UUID, key, or number"`
	NoteID int64  `path:"note_id" minimum:"1" doc:"Operator hunk note ID"`
}

type promoteHunkNoteInput[PromoteBody any] struct {
	ID     string      `path:"id" doc:"Task UUID, key, or number"`
	NoteID int64       `path:"note_id" minimum:"1" doc:"Operator hunk note ID"`
	Body   PromoteBody `body:""`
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

// RegisterHunkNotesAPI registers the private operator hunk note and team review thread endpoints.
func RegisterHunkNotesAPI[ListResp, CreateBody, Note, UpdateBody, DeleteResp, PromoteBody, PromoteResp any](
	api huma.API,
	h HunkNotesHandlers[ListResp, CreateBody, Note, UpdateBody, DeleteResp, PromoteBody, PromoteResp],
) {
	registerHunkNotesReadCreateAPI(api, h)
	registerHunkNotesItemAPI(api, h)
}

func registerHunkNotesReadCreateAPI[ListResp, CreateBody, Note, UpdateBody, DeleteResp, PromoteBody, PromoteResp any](
	api huma.API,
	h HunkNotesHandlers[ListResp, CreateBody, Note, UpdateBody, DeleteResp, PromoteBody, PromoteResp],
) {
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
	}, func(ctx context.Context, in *listHunkNotesInput) (*hunkNotesOutput[ListResp], error) {
		if err := requirePrivateHunkNotesPrincipal(ctx); err != nil {
			return nil, err
		}
		var reqID *int64
		if in.RequestID > 0 {
			v := in.RequestID
			reqID = &v
		}
		resp, err := h.List(ctx, HunkNotesListQuery{
			TaskRef: in.ID, Part: in.Part, RequestID: reqID, Status: in.Status,
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &hunkNotesOutput[ListResp]{CacheControl: "no-store", Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "create-task-hunk-note",
		Method:       http.MethodPost,
		Path:         "/api/tasks/{id}/hunk-notes",
		Tags:         []string{"Work"},
		Summary:      "Create a private operator hunk note or reply in a team review thread (ADR-0062, ADR-0063)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors:       hunkNoteMutationErrors,
	}, func(ctx context.Context, in *createHunkNoteInput[CreateBody]) (*hunkNotesOutput[Note], error) {
		if err := requirePrivateHunkNotesPrincipal(ctx); err != nil {
			return nil, err
		}
		note, err := h.Create(ctx, in.ID, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &hunkNotesOutput[Note]{CacheControl: "no-store", Body: note}, nil
	})
}

func registerHunkNotesItemAPI[ListResp, CreateBody, Note, UpdateBody, DeleteResp, PromoteBody, PromoteResp any](
	api huma.API,
	h HunkNotesHandlers[ListResp, CreateBody, Note, UpdateBody, DeleteResp, PromoteBody, PromoteResp],
) {
	huma.Register(api, huma.Operation{
		OperationID:  "update-task-hunk-note",
		Method:       http.MethodPatch,
		Path:         "/api/tasks/{id}/hunk-notes/{note_id}",
		Tags:         []string{"Work"},
		Summary:      "Update body or active/resolved status of a private operator hunk note",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors:       hunkNoteMutationErrors,
	}, func(ctx context.Context, in *updateHunkNoteInput[UpdateBody]) (*hunkNotesOutput[Note], error) {
		if err := requirePrivateHunkNotesPrincipal(ctx); err != nil {
			return nil, err
		}
		note, err := h.Update(ctx, in.ID, in.NoteID, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &hunkNotesOutput[Note]{CacheControl: "no-store", Body: note}, nil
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
	}, func(ctx context.Context, in *deleteHunkNoteInput) (*hunkNotesOutput[DeleteResp], error) {
		if err := requirePrivateHunkNotesPrincipal(ctx); err != nil {
			return nil, err
		}
		resp, err := h.Delete(ctx, in.ID, in.NoteID)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &hunkNotesOutput[DeleteResp]{CacheControl: "no-store", Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "promote-task-hunk-note",
		Method:       http.MethodPost,
		Path:         "/api/tasks/{id}/hunk-notes/{note_id}/promote",
		Tags:         []string{"Work"},
		Summary:      "Explicitly promote a private hunk note into an immutable review_diff_comment",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors:       hunkNoteMutationErrors,
	}, func(ctx context.Context, in *promoteHunkNoteInput[PromoteBody]) (*hunkNotesOutput[PromoteResp], error) {
		if err := requirePrivateHunkNotesPrincipal(ctx); err != nil {
			return nil, err
		}
		resp, err := h.Promote(ctx, in.ID, in.NoteID, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &hunkNotesOutput[PromoteResp]{CacheControl: "no-store", Body: resp}, nil
	})
}
