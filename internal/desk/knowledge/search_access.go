package knowledge

import (
	"errors"
	"net/http"

	"vernier/internal/rag"
)

func restrictedSearch(err error) (SearchResponse, int) {
	res := SearchResponse{Status: rag.StatusAccessUnknown, Reason: "Доступ к источнику не подтверждён.", Hits: []rag.Hit{}}
	if errors.Is(err, rag.ErrAccessDenied) {
		res.Status = rag.StatusAccessDenied
		res.Reason = "Нет доступа к источнику."
	}
	return res, http.StatusForbidden
}
