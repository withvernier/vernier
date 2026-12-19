package desk

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type projectEntry struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Port int    `json:"port"`
}

// Only the owner's private local file supplies destinations. Never probe another Desk.
func (a *App) projectDirectory(host string) []projectEntry {
	if a.identity.ProjectID == "" || !strings.HasPrefix(host, "127.0.0.1:") {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	dir := filepath.Join(home, ".vernier")
	stat, err := os.Lstat(dir)
	if err != nil || !stat.IsDir() || !ownedCheckPath(stat) || stat.Mode().Perm()&0022 != 0 {
		return nil
	}
	path := filepath.Join(dir, "projects.json")
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || !ownedCheckPath(before) || before.Mode().Perm()&0077 != 0 {
		return nil
	}
	if repo, ok := a.repos[a.project]; ok {
		full, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil
		}
		if rel, err := filepath.Rel(repo.Path, full); err != nil || filepath.IsLocal(rel) {
			return nil
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, before) || !ownedCheckPath(info) || info.Mode().Perm()&0077 != 0 {
		return nil
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || !utf8.Valid(data) {
		return nil
	}
	return parseProjectDirectory(data, a.identity.ProjectID, host)
}

func parseProjectDirectory(data []byte, current, host string) []projectEntry {
	var entries []projectEntry
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&entries) != nil || dec.Decode(new(any)) != io.EOF || len(entries) > 100 {
		return nil
	}
	ids, names, ports := map[string]bool{}, map[string]bool{}, map[int]bool{}
	found := false
	for _, p := range entries {
		name := strings.ToLower(p.Name)
		if !syncUUIDPattern.MatchString(p.ID) || strings.ToLower(p.ID) != p.ID ||
			p.Port < 1024 || p.Port > 65535 || name == "" || strings.TrimSpace(name) != name ||
			utf8.RuneCountInString(p.Name) > 80 || strings.IndexFunc(p.Name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 ||
			ids[p.ID] || names[name] || ports[p.Port] {
			return nil
		}
		ids[p.ID], names[name], ports[p.Port] = true, true, true
		if p.ID == current && host == "127.0.0.1:"+strconv.Itoa(p.Port) {
			found = true
		}
	}
	if !found {
		return nil
	}
	return entries
}

// Strip the project prefix before routing so the same host, origin and API checks apply.
func (a *App) projectRoutes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/p/") {
			next.ServeHTTP(w, r)
			return
		}
		id, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/p/"), "/")
		if !ok || id == "" || id != a.identity.ProjectID || (rest != "" && !strings.HasPrefix(rest, "api/") && !strings.HasPrefix(rest, "files/")) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			http.Error(w, "Проект недоступен по этому адресу. Проверьте порт в списке проектов.", http.StatusNotFound)
			return
		}
		http.StripPrefix("/p/"+id, next).ServeHTTP(w, r)
	})
}
