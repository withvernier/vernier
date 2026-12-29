package knowledge

import (
	"context"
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
	preview, status, errMsg := a.ReadRawQuery(r.Context(), r.URL.RawQuery)
	if errMsg != "" {
		deskkit.WriteSecurityError(w, r, status, errMsg)
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, preview)
}

// ReadRawQuery validates the raw query string and reads a redacted UTF-8 blob from Git.
func (a GitPreview) ReadRawQuery(ctx context.Context, rawQuery string) (GitFilePreview, int, string) {
	q, err := url.ParseQuery(rawQuery)
	name, head, key := q.Get("path"), q.Get("head"), q.Get("repo")
	if err != nil || len(q["path"]) != 1 || len(q["head"]) > 1 || len(q["repo"]) > 1 || !validGitPreviewPath(name) {
		return GitFilePreview{}, http.StatusBadRequest, "Укажите точный относительный путь к файлу в Git."
	}
	repo, ok := a.Repo()
	if !ok || (key != "" && key != a.Project) {
		return GitFilePreview{}, http.StatusNotFound, "Репозиторий проекта недоступен."
	}
	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if head == "" {
		head, err = repo.Head(readCtx, repo.Branch)
		if err != nil {
			return GitFilePreview{}, http.StatusServiceUnavailable, "Целевая ветка Git недоступна."
		}
	} else {
		head = strings.ToLower(head)
		if !gitSHAPattern.MatchString(head) {
			return GitFilePreview{}, http.StatusBadRequest, "Укажите полный SHA коммита."
		}
		if repo.CheckCommit(readCtx, head) != nil {
			return GitFilePreview{}, http.StatusNotFound, "Коммит не найден в репозитории проекта."
		}
	}

	// Read a single literal blob from the pinned tree, never the checkout.
	files, err := repo.DocumentsWithLimit(readCtx, head, 1, MaxGitFilePreviewBytes, func(path string) bool { return path == name }, name)
	if err != nil {
		return GitFilePreview{}, http.StatusUnprocessableEntity, "Доступны только обычные файлы Git размером до 256 КиБ."
	}
	body, ok := files[name]
	if !ok {
		return GitFilePreview{}, http.StatusNotFound, "Файл не найден в выбранном коммите."
	}
	if !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return GitFilePreview{}, http.StatusUnprocessableEntity, "Доступны только текстовые файлы в UTF-8."
	}
	text, _, err := security.Redact(readCtx, body)
	if err != nil || len(text) > MaxGitFilePreviewBytes {
		return GitFilePreview{}, http.StatusUnprocessableEntity, "Не удалось безопасно показать файл."
	}
	return GitFilePreview{Path: name, Head: head, Text: text}, http.StatusOK, ""
}
