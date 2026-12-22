package openspec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"vernier/internal/langast"
)

const DefaultHTTPSnapshot = ".vernier/http-routes.json"

type HTTPRegistration struct {
	Method   string `json:"method"`
	Path     string `json:"path"`
	AutoHead bool   `json:"autoHead,omitempty"`
	Index    int    `json:"index"`
}
type HTTPRoute struct {
	Method        string               `json:"method"`
	Path          string               `json:"path"`
	Status        string               `json:"status"`
	Consumer      string               `json:"consumer"`
	Registrations []langast.HTTPCall   `json:"registrations"`
	Snapshot      []HTTPRegistration   `json:"snapshot"`
	Clients       []langast.HTTPSource `json:"clients"`
	Tests         []langast.HTTPSource `json:"tests"`
	Scenarios     []langast.HTTPSource `json:"scenarios"`
}
type HTTPRegistry struct {
	Routes   []*HTTPRoute       `json:"routes"`
	Dynamic  []langast.HTTPCall `json:"dynamic"`
	Snapshot string             `json:"snapshot,omitempty"`
	Coverage langast.Coverage   `json:"coverage"`
	Warnings []string           `json:"warnings,omitempty"`
}

func readHTTPSnapshot(dir, name string) ([]HTTPRegistration, string, error) {
	optional := name == ""
	if optional {
		name = DefaultHTTPSnapshot
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	st, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && optional {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if !st.Mode().IsRegular() || st.Size() > 8<<20 {
		return nil, "", fmt.Errorf("нужен обычный файл снимка до 8 МБ")
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return nil, "", err
	}
	var rows []HTTPRegistration
	if err = json.Unmarshal(data, &rows); err != nil || rows == nil {
		return nil, "", fmt.Errorf("ожидался JSON-массив маршрутов в %s", name)
	}
	for i := range rows {
		r := &rows[i]
		r.Index = i + 1
		r.Method = strings.ToUpper(r.Method)
		if !langast.HTTPMethod(r.Method) || !strings.HasPrefix(r.Path, "/") || strings.ContainsAny(r.Path, "\n\r ") || r.AutoHead && r.Method != "HEAD" {
			return nil, "", fmt.Errorf("некорректный маршрут %s #%d", name, i+1)
		}
	}
	return rows, name, nil
}

func routeKey(method, path string) string { return method + " " + langast.HTTPPattern(path) }

func newHTTPRoute(method, path string) *HTTPRoute {
	return &HTTPRoute{Method: method, Path: path, Consumer: "unknown",
		Registrations: []langast.HTTPCall{}, Clients: []langast.HTTPSource{},
		Tests: []langast.HTTPSource{}, Scenarios: []langast.HTTPSource{}, Snapshot: []HTTPRegistration{}}
}

func BuildHTTPRegistry(ctx context.Context, dir, snapshot string) (HTTPRegistry, error) {
	rows, name, err := readHTTPSnapshot(dir, snapshot)
	if err != nil {
		return HTTPRegistry{}, err
	}
	calls, cov, err := langast.HTTPCalls(ctx, dir)
	if err != nil {
		return HTTPRegistry{}, err
	}
	reg := HTTPRegistry{Snapshot: name, Coverage: cov, Routes: []*HTTPRoute{}, Dynamic: []langast.HTTPCall{}}
	cat, loadErr := Load(dir)
	if loadErr != nil {
		reg.Warnings = append(reg.Warnings, "Каталог OpenSpec неполон или отсутствует")
	}
	index := map[string]*HTTPRoute{}
	ensure := func(method, path string) *HTTPRoute {
		key := routeKey(method, path)
		if index[key] == nil {
			r := newHTTPRoute(method, path)
			index[key] = r
			reg.Routes = append(reg.Routes, r)
		}
		return index[key]
	}
	var clients []langast.HTTPCall
	for _, c := range calls {
		enrichHTTPSource(&c.Source, cat.Architecture)
		if c.Handler != nil {
			enrichHTTPSource(c.Handler, cat.Architecture)
		}
		if c.Server && langast.HTTPTestFile(c.Source.File) {
			continue
		}
		if c.Path == "" || !langast.HTTPMethod(c.Method) {
			if !langast.HTTPTestFile(c.Source.File) && !isServiceWorkerAsset(c.Source.File) {
				reg.Dynamic = append(reg.Dynamic, c)
			}
		} else if c.Server {
			r := ensure(c.Method, c.Path)
			r.Registrations = append(r.Registrations, c)
		} else {
			clients = append(clients, c)
		}
	}
	for _, row := range rows {
		if !row.AutoHead {
			ensure(row.Method, row.Path)
		}
	}
	for _, row := range rows {
		method := row.Method
		if row.AutoHead && index[routeKey("GET", row.Path)] != nil && index[routeKey("HEAD", row.Path)] == nil {
			method = "GET"
		}
		r := ensure(method, row.Path)
		r.Snapshot = append(r.Snapshot, row)
	}
	for _, r := range reg.Routes {
		switch {
		case name == "":
			r.Status = "code"
		case len(r.Registrations) == 0:
			r.Status = "snapshot_only"
		case !slices.ContainsFunc(r.Snapshot, func(s HTTPRegistration) bool { return s.Method == r.Method }):
			r.Status = "code_only"
		default:
			r.Status = "matched"
		}
	}
	attachHTTPClients(&reg, clients)
	for _, r := range reg.Routes {
		linkHTTPTests(r, cat)
	}
	slices.SortFunc(reg.Routes, func(a, b *HTTPRoute) int { return strings.Compare(a.Path+" "+a.Method, b.Path+" "+b.Method) })
	return reg, nil
}

func isServiceWorkerAsset(file string) bool {
	return path.Base(file) == "sw.js" || strings.HasPrefix(file, "web/public/")
}

func enrichHTTPSource(src *langast.HTTPSource, arch Architecture) {
	for _, h := range ResolvePathHints(arch, []string{src.File}) {
		src.Components = append(src.Components, h.Component)
	}
}

func attachHTTPClients(reg *HTTPRegistry, calls []langast.HTTPCall) {
	registered := reg.Routes
	unmatched := map[string]*HTTPRoute{}
	for _, c := range calls {
		var match *HTTPRoute
		best := -1
		for _, r := range registered {
			if r.Method != c.Method && !(c.Method == "HEAD" && slices.ContainsFunc(r.Snapshot, func(s HTTPRegistration) bool { return s.AutoHead })) {
				continue
			}
			score := langast.HTTPMatch(r.Path, c.Path)
			if score < 0 {
				continue
			}
			if r.Method == c.Method {
				score++
			}
			if score > best {
				best, match = score, r
			} else if score == best {
				match = nil
			}
		}
		if match == nil {
			if langast.HTTPTestFile(c.Source.File) {
				continue
			}
			key := routeKey(c.Method, c.Path)
			if unmatched[key] == nil {
				unmatched[key] = newHTTPRoute(c.Method, c.Path)
				unmatched[key].Status = "client_only"
				reg.Routes = append(reg.Routes, unmatched[key])
			}
			match = unmatched[key]
		}
		if langast.HTTPTestFile(c.Source.File) {
			match.Tests = append(match.Tests, c.Source)
		} else {
			match.Clients = append(match.Clients, c.Source)
			match.Consumer = "observed"
		}
	}
}

func linkHTTPTests(r *HTTPRoute, cat Catalog) {
	for _, tr := range cat.Architecture.Traces {
		for _, c := range r.Registrations {
			if c.Handler == nil || c.Handler.File != tr.File || c.Handler.Symbol != tr.Symbol {
				continue
			}
			file, test, _ := strings.Cut(tr.Test, "#")
			r.Tests = append(r.Tests, langast.HTTPSource{File: file, Symbol: test, Components: []string{tr.Component}})
			break
		}
	}
	if len(r.Tests) == 0 {
		return
	}
	for _, sp := range cat.Specs {
		for _, req := range sp.Requirements {
			for _, sc := range req.Scenarios {
				for _, ref := range sc.Tests {
					file, anchor, _ := strings.Cut(ref, "#")
					if slices.ContainsFunc(r.Tests, func(t langast.HTTPSource) bool { return t.File == file && (anchor == "" || anchor == t.Symbol) }) {
						r.Scenarios = append(r.Scenarios, langast.HTTPSource{File: sp.Path, Symbol: sc.Name})
						break
					}
				}
			}
		}
	}
}
