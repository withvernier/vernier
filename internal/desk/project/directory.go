package project

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"vernier/internal/desk/deskkit"
	"vernier/internal/runtimeconfig"
)

type ProjectEntry struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Port   int    `json:"port,omitempty"`
	Origin string `json:"origin,omitempty"`
}

// Only the owner's private local file (or explicitly configured container file) supplies destinations.
// Never probe another Desk.
func Directory(current, host string, repoPath *string) []ProjectEntry {
	host = strings.TrimSpace(host)
	if current == "" || host == "" || isLoopbackAliasHost(host) {
		return nil
	}
	path, ok := resolveProjectsFilePath()
	if !ok {
		return nil
	}
	var data []byte
	if runtimeconfig.IsContainerMode() {
		data = readContainerDirectoryFile(path, repoPath)
	} else {
		data = readPrivateDirectoryFile(path, repoPath)
	}
	if len(data) == 0 {
		return nil
	}
	return ParseDirectory(data, current, host)
}

// DirectoryFromEntries validates an explicit project directory against the current project ID and host/origin.
func DirectoryFromEntries(current, host string, entries []ProjectEntry) []ProjectEntry {
	host = strings.TrimSpace(host)
	if current == "" || host == "" || isLoopbackAliasHost(host) {
		return nil
	}
	return validateDirectoryEntries(entries, current, host)
}

func isLoopbackAliasHost(host string) bool {
	lower := strings.ToLower(host)
	return lower == "localhost" || strings.HasPrefix(lower, "localhost:")
}

func resolveProjectsFilePath() (string, bool) {
	if explicit := strings.TrimSpace(os.Getenv("VRN_PROJECTS_FILE")); explicit != "" {
		if !filepath.IsAbs(explicit) {
			return "", false
		}
		return filepath.Clean(explicit), true
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", false
	}
	return filepath.Join(home, ".vernier", "projects.json"), true
}

func pathInsideRepo(path string, repoPath *string) bool {
	if repoPath == nil {
		return false
	}
	full, err := filepath.EvalSymlinks(path)
	if err != nil {
		return true
	}
	// Resolve both sides, including platform aliases such as /var on macOS.
	root, err := filepath.EvalSymlinks(*repoPath)
	if err != nil {
		return true
	}
	rel, err := filepath.Rel(root, full)
	return err != nil || filepath.IsLocal(rel)
}

func readPrivateDirectoryFile(path string, repoPath *string) []byte {
	dir := filepath.Dir(path)
	stat, err := os.Lstat(dir)
	if err != nil || !stat.IsDir() || !deskkit.OwnedCheckPath(stat) || stat.Mode().Perm()&0022 != 0 {
		return nil
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || !deskkit.OwnedCheckPath(before) || before.Mode().Perm()&0077 != 0 {
		return nil
	}
	if pathInsideRepo(path, repoPath) {
		return nil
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
	return readBoundedDirectoryBytes(f)
}

func readContainerDirectoryFile(path string, repoPath *string) []byte {
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode().Perm()&0002 != 0 {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0002 != 0 {
		return nil
	}
	if pathInsideRepo(path, repoPath) {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	return readBoundedDirectoryBytes(f)
}

func readBoundedDirectoryBytes(r io.Reader) []byte {
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(data) > limit || !utf8.Valid(data) {
		return nil
	}
	return data
}

var directoryID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func ParseDirectory(data []byte, current, host string) []ProjectEntry {
	var entries []ProjectEntry
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&entries) != nil || dec.Decode(new(any)) != io.EOF {
		return nil
	}
	return validateDirectoryEntries(entries, current, strings.TrimSpace(host))
}

func validateDirectoryEntries(entries []ProjectEntry, current, host string) []ProjectEntry {
	if len(entries) == 0 || len(entries) > 100 || current == "" || host == "" {
		return nil
	}
	ids, names, ports := map[string]bool{}, map[string]bool{}, map[int]bool{}
	found := false
	for _, p := range entries {
		name := strings.ToLower(p.Name)
		if !directoryID.MatchString(p.ID) ||
			name == "" || strings.TrimSpace(name) != name ||
			utf8.RuneCountInString(p.Name) > 80 ||
			strings.IndexFunc(p.Name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 ||
			ids[p.ID] || names[name] {
			return nil
		}
		if p.Origin != "" {
			if !validRemoteOrigin(p.Origin) {
				return nil
			}
			if p.Port != 0 {
				if p.Port < 1024 || p.Port > 65535 || ports[p.Port] {
					return nil
				}
				ports[p.Port] = true
			}
			if p.ID == current && matchesRemoteOrigin(p.Origin, host) {
				found = true
			}
		} else {
			if p.Port < 1024 || p.Port > 65535 || ports[p.Port] {
				return nil
			}
			ports[p.Port] = true
			if p.ID == current && host == "127.0.0.1:"+strconv.Itoa(p.Port) {
				found = true
			}
		}
		ids[p.ID], names[name] = true, true
	}
	if !found {
		return nil
	}
	return entries
}

func validRemoteOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.Host != strings.ToLower(u.Host) {
		return false
	}
	if u.User != nil || u.Path != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || strings.Contains(raw, "#") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || n == 443 || strconv.Itoa(n) != port {
			return false
		}
	}
	return true
}

func matchesRemoteOrigin(origin, host string) bool {
	lowerHost := strings.ToLower(strings.TrimSpace(host))
	if lowerHost == origin {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return lowerHost == u.Host
}

func isAllowedProjectSubpath(rest string) bool {
	return rest == "" ||
		strings.HasPrefix(rest, "api/") ||
		strings.HasPrefix(rest, "files/") ||
		rest == "mcp" ||
		strings.HasPrefix(rest, "mcp/")
}

// Strip the project prefix before routing so the same host, origin and API checks apply.
func Routes(current func() string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/p/") {
			next.ServeHTTP(w, r)
			return
		}
		id, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/p/"), "/")
		if !ok || id == "" || id != current() || !isAllowedProjectSubpath(rest) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			http.Error(w, "Проект недоступен по этому адресу. Проверьте порт в списке проектов.", http.StatusNotFound)
			return
		}
		http.StripPrefix("/p/"+id, next).ServeHTTP(w, r)
	})
}
