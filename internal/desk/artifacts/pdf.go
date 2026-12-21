package artifacts

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type PDF struct {
	Name, Digest string
	Content      []byte `json:"-"`
}

var pdfName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,95}\.pdf$`)

func ReadPDFs(repo string, names []string) ([]PDF, error) {
	var files []PDF
	root, err := os.OpenRoot(repo)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	seen := map[string]bool{}
	for _, name := range names {
		if !pdfName.MatchString(name) || seen[name] {
			return nil, deskkit.Problem("Укажите разные имена PDF из output/pdf")
		}
		seen[name] = true
		path := "output/pdf/" + name
		info, e := root.Lstat(path)
		if e != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
			return nil, deskkit.Problem("Нужен обычный PDF до 8 МиБ в output/pdf")
		}
		f, e := root.Open(path)
		if e != nil {
			return nil, deskkit.Problem("Не удалось открыть PDF")
		}
		b, e := io.ReadAll(io.LimitReader(f, (8<<20)+1))
		f.Close()
		if e != nil || len(b) > 8<<20 || !bytes.HasPrefix(b, []byte("%PDF-")) {
			return nil, deskkit.Problem("Некорректный PDF")
		}
		files = append(files, PDF{name, fmt.Sprintf("%x", sha256.Sum256(b)), b})
	}

	return files, nil
}

func (a *Service) PDF(w http.ResponseWriter, r *http.Request) {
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
	b, err := dbgen.New(a.DB).SpecGetDeskPDFContent(r.Context(), dbgen.SpecGetDeskPDFContentParams{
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
	_, _ = w.Write(b)
}
