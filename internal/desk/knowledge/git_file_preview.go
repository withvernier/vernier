package knowledge

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

const (
	GitFilePreviewPath     = "/api/git/file"
	MaxGitFilePreviewBytes = 256 << 10
)

type GitFilePreview struct {
	Path string `json:"path"`
	Head string `json:"head"`
	Text string `json:"text"`
}

var gitSHAPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

type GitPreview struct {
	Repo    deskkit.RepoProvider[gitcheck.Repository]
	Project string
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

func (a GitPreview) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	name, head, key := q.Get("path"), q.Get("head"), q.Get("repo")
	if err != nil || len(q["path"]) != 1 || len(q["head"]) > 1 || len(q["repo"]) > 1 || !validGitPreviewPath(name) {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Укажите точный относительный путь к файлу в Git.")
		return
	}
	repo, ok := a.Repo()
	if !ok || (key != "" && key != a.Project) {
		deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Репозиторий проекта недоступен.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if head == "" {
		head, err = repo.Head(ctx, repo.Branch)
		if err != nil {
			deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "Целевая ветка Git недоступна.")
			return
		}
	} else {
		head = strings.ToLower(head)
		if !gitSHAPattern.MatchString(head) {
			deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Укажите полный SHA коммита.")
			return
		}
		if repo.CheckCommit(ctx, head) != nil {
			deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Коммит не найден в репозитории проекта.")
			return
		}
	}

	// Read a single literal blob from the pinned tree, never the checkout.
	files, err := repo.DocumentsWithLimit(ctx, head, 1, MaxGitFilePreviewBytes, func(path string) bool { return path == name }, name)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusUnprocessableEntity, "Доступны только обычные файлы Git размером до 256 КиБ.")
		return
	}
	body, ok := files[name]
	if !ok {
		deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Файл не найден в выбранном коммите.")
		return
	}
	if !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		deskkit.WriteSecurityError(w, r, http.StatusUnprocessableEntity, "Доступны только текстовые файлы в UTF-8.")
		return
	}
	text, _, err := security.Redact(ctx, body)
	if err != nil || len(text) > MaxGitFilePreviewBytes {
		deskkit.WriteSecurityError(w, r, http.StatusUnprocessableEntity, "Не удалось безопасно показать файл.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(GitFilePreview{Path: name, Head: head, Text: text})
}
