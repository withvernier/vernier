package project

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"vernier/internal/desk/deskkit"
)

type ProjectEntry struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Port int    `json:"port"`
}

// Only the owner's private local file supplies destinations. Never probe another Desk.
func Directory(current, host string, repoPath *string) []ProjectEntry {
	if current == "" || !strings.HasPrefix(host, "127.0.0.1:") {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	dir := filepath.Join(home, ".vernier")
	stat, err := os.Lstat(dir)
	if err != nil || !stat.IsDir() || !deskkit.OwnedCheckPath(stat) || stat.Mode().Perm()&0022 != 0 {
		return nil
	}
	path := filepath.Join(dir, "projects.json")
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || !deskkit.OwnedCheckPath(before) || before.Mode().Perm()&0077 != 0 {
		return nil
	}
	if repoPath != nil {
		full, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil
		}
		// Resolve both sides, including platform aliases such as /var on macOS.
		root, err := filepath.EvalSymlinks(*repoPath)
		if err != nil {
			return nil
		}
		if rel, err := filepath.Rel(root, full); err != nil || filepath.IsLocal(rel) {
			return nil
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, before) || !deskkit.OwnedCheckPath(info) || info.Mode().Perm()&0077 != 0 {
		return nil
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || !utf8.Valid(data) {
		return nil
	}
	return ParseDirectory(data, current, host)
}

var directoryID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func ParseDirectory(data []byte, current, host string) []ProjectEntry {
	var entries []ProjectEntry
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&entries) != nil || dec.Decode(new(any)) != io.EOF || len(entries) > 100 {
		return nil
	}
	ids, names, ports := map[string]bool{}, map[string]bool{}, map[int]bool{}
	found := false
	for _, p := range entries {
		name := strings.ToLower(p.Name)
		if !directoryID.MatchString(p.ID) ||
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
func Routes(current func() string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/p/") {
			next.ServeHTTP(w, r)
			return
		}
		id, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/p/"), "/")
		if !ok || id == "" || id != current() || (rest != "" && !strings.HasPrefix(rest, "api/") && !strings.HasPrefix(rest, "files/")) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			http.Error(w, "Проект недоступен по этому адресу. Проверьте порт в списке проектов.", http.StatusNotFound)
			return
		}
		http.StripPrefix("/p/"+id, next).ServeHTTP(w, r)
	})
}
