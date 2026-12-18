package desk

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"

	"vernier/internal/desk/dbgen"
)

type attachment struct {
	Name, Digest string
	content      []byte
}

var pdfName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,95}\.pdf$`)

func (w work) freeze(c Command, rows []byte) (string, []attachment, error) {
	limit := 32
	if c.OpenSpec != nil {
		limit = 96
	}
	if len(c.Spec) > limit<<10 || strings.ContainsRune(c.Spec, 0) || len(c.PDF) > 3 {
		return "", nil, problem(fmt.Sprintf("Спецификация до %d КиБ и не более трех PDF", limit))
	}
	var files []attachment
	if len(c.PDF) > 0 {
		if w.app.project == "" {
			return "", nil, problem("Для PDF нужен рабочий проект")
		}
		root, err := os.OpenRoot(w.app.repos[w.app.project].Path)
		if err != nil {
			return "", nil, err
		}
		defer root.Close()
		seen := map[string]bool{}
		for _, name := range c.PDF {
			if !pdfName.MatchString(name) || seen[name] {
				return "", nil, problem("Укажите разные имена PDF из output/pdf")
			}
			seen[name] = true
			path := "output/pdf/" + name
			info, e := root.Lstat(path)
			if e != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
				return "", nil, problem("Нужен обычный PDF до 8 МиБ в output/pdf")
			}
			f, e := root.Open(path)
			if e != nil {
				return "", nil, problem("Не удалось открыть PDF")
			}
			b, e := io.ReadAll(io.LimitReader(f, (8<<20)+1))
			f.Close()
			if e != nil || len(b) > 8<<20 || !bytes.HasPrefix(b, []byte("%PDF-")) {
				return "", nil, problem("Некорректный PDF")
			}
			files = append(files, attachment{name, fmt.Sprintf("%x", sha256.Sum256(b)), b})
		}
	}
	if c.Spec != "" || len(files) > 0 {
		var err error
		rows, err = json.Marshal(struct {
			Rows     []Criteria
			Spec     string
			Files    []attachment
			OpenSpec bool `json:",omitempty"`
		}{c.Rows, c.Spec, files, c.OpenSpec != nil})
		if err != nil {
			return "", nil, err
		}
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(rows)), files, nil
}

func (a *App) pdf(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	name := r.PathValue("name")
	site := r.Header.Get("Sec-Fetch-Site")
	if site != "" && site != "none" && site != "same-origin" {
		http.Error(w, "Откройте документ из письма", 403)
		return
	}
	if err != nil || id < 1 || !pdfName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	b, err := dbgen.New(a.db).SpecGetDeskPDFContent(r.Context(), dbgen.SpecGetDeskPDFContentParams{
		RequestID: id,
		Name:      name,
	})
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", "inline; filename=\""+name+"\"")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Write(b)
}
