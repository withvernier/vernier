package desk

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/internal/security"
)

const (
	gitFilePreviewPath     = "/api/git/file"
	maxGitFilePreviewBytes = 256 << 10
)

type gitFilePreview struct {
	Path string `json:"path"`
	Head string `json:"head"`
	Text string `json:"text"`
}

func init() {
	RegisterFeatureMux("git-file-preview", func(mux *http.ServeMux, a *App) {
		mux.HandleFunc("GET "+gitFilePreviewPath, a.handleGitFilePreview)
	})
	// Override the general agent GET allowlist for /api/git/.
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: gitFilePreviewPath, AllowedRoles: []PrincipalRole{RoleOperator}})
}

func validGitPreviewPath(name string) bool {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, ":\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

func (a *App) handleGitFilePreview(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	name, head, key := q.Get("path"), q.Get("head"), q.Get("repo")
	if err != nil || len(q["path"]) != 1 || len(q["head"]) > 1 || len(q["repo"]) > 1 || !validGitPreviewPath(name) {
		writeSecurityError(w, r, http.StatusBadRequest, "Укажите точный относительный путь к файлу в Git.")
		return
	}
	repo, ok := a.knowledgeRepo()
	if !ok || (key != "" && key != a.project) {
		writeSecurityError(w, r, http.StatusNotFound, "Репозиторий проекта недоступен.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if head == "" {
		head, err = repo.Head(ctx, repo.Branch)
		if err != nil {
			writeSecurityError(w, r, http.StatusServiceUnavailable, "Целевая ветка Git недоступна.")
			return
		}
	} else {
		head = strings.ToLower(head)
		if !gitSHAPattern.MatchString(head) {
			writeSecurityError(w, r, http.StatusBadRequest, "Укажите полный SHA коммита.")
			return
		}
		if repo.CheckCommit(ctx, head) != nil {
			writeSecurityError(w, r, http.StatusNotFound, "Коммит не найден в репозитории проекта.")
			return
		}
	}

	// Read a single literal blob from the pinned tree, never the checkout.
	files, err := repo.DocumentsWithLimit(ctx, head, 1, maxGitFilePreviewBytes, func(path string) bool { return path == name }, name)
	if err != nil {
		writeSecurityError(w, r, http.StatusUnprocessableEntity, "Доступны только обычные файлы Git размером до 256 КиБ.")
		return
	}
	body, ok := files[name]
	if !ok {
		writeSecurityError(w, r, http.StatusNotFound, "Файл не найден в выбранном коммите.")
		return
	}
	if !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		writeSecurityError(w, r, http.StatusUnprocessableEntity, "Доступны только текстовые файлы в UTF-8.")
		return
	}
	text, _, err := security.Redact(ctx, body)
	if err != nil || len(text) > maxGitFilePreviewBytes {
		writeSecurityError(w, r, http.StatusUnprocessableEntity, "Не удалось безопасно показать файл.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(gitFilePreview{Path: name, Head: head, Text: text})
}
