package ctx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const maxBytes = 16 << 20

var uuid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func decode(r io.Reader, dst any) error {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return fmt.Errorf("не удалось прочитать данные")
	}
	if len(data) > maxBytes {
		return fmt.Errorf("превышен лимит 16 МиБ")
	}
	if !utf8.Valid(data) || json.Unmarshal(data, dst) != nil {
		return fmt.Errorf("некорректный JSON")
	}
	return nil
}

func Read(r io.Reader) (Snapshot, error) {
	var s Snapshot
	err := decode(r, &s)
	return s, err
}

// Fetch repeats the workflow read to detect concurrent submissions during comparison.
func Fetch(ctx context.Context, hub, id, token string) (Snapshot, error) {
	if !uuid.MatchString(id) {
		return Snapshot{}, fmt.Errorf("укажите UUID задачи в нижнем регистре")
	}
	u, err := url.Parse(hub)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return Snapshot{}, fmt.Errorf("укажите базовый URL Hub без авторизации, параметров и фрагмента")
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && ip.IsLoopback()) {
		return Snapshot{}, fmt.Errorf("нужен HTTPS или локальный IP-адрес")
	}
	if strings.TrimSpace(token) == "" || strings.ContainsAny(token, "\r\n") {
		return Snapshot{}, fmt.Errorf("требуется VRN_COMPARE_TOKEN")
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	get := func(resource string, dst any) error {
		endpoint := u.JoinPath("api/v1/tasks", id, resource)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			return fmt.Errorf("некорректный адрес Hub")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Cache-Control", "no-cache")
		res, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("GET %s не выполнен", resource)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("GET %s: HTTP %d", resource, res.StatusCode)
		}
		if err = decode(res.Body, dst); err != nil {
			return fmt.Errorf("GET %s: %w", resource, err)
		}
		return nil
	}
	s := Snapshot{TaskID: id}
	if err = get("workflow", &s.Workflow); err != nil {
		return Snapshot{}, err
	}
	if err = get("continuity", &s.Continuity); err != nil {
		return Snapshot{}, err
	}
	if err = get("traceability", &s.Trace); err != nil {
		return Snapshot{}, err
	}
	var last Workflow
	if err = get("workflow", &last); err != nil {
		return Snapshot{}, err
	}
	if s.Workflow == nil || s.Continuity == nil || s.Trace == nil || last.Ready == nil {
		return Snapshot{}, fmt.Errorf("неполный ответ Hub")
	}
	if s.Workflow.Revision != last.Revision {
		return Snapshot{}, fmt.Errorf("workflow изменился между чтениями, повторите сравнение")
	}
	return s, nil
}
