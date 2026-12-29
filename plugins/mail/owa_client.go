package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Azure/go-ntlmssp"

	"vernier/pkg/pluginapi"
)

const (
	owaCanaryCookieName   = "X-OWA-CANARY"
	maxServiceRespBytes   = 16 << 20 // 16 MiB JSON response cap
	defaultRecentLimit    = 20
	maxRecentLimit        = 100
	maxFoldersLimit       = 500
	owaDialTimeout        = 5 * time.Second
	owaRequestServerVer   = "Exchange2016"
	owaHeaderXRequestedBy = "XMLHttpRequest"
)

// OWAClient is a pure-Go Exchange 2016/2019 OWA (service.svc) client over NTLM v2.
// Session cookies and X-OWA-CANARY live exclusively in memory.
type OWAClient struct {
	cfg       Config
	transport *http.Transport
	http      *http.Client

	sessionMu sync.Mutex
	jar       *cookiejar.Jar
}

// NewOWAClient constructs a configured OWAClient with NTLM v2, optional resolve_ip pinning,
// custom Root CA TLS, proxy bypass, and an in-memory cookie jar.
func NewOWAClient(cfg Config) (*OWAClient, error) {
	if cfg.BaseURL == nil {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "base_url не задан"}
	}
	tlsCfg, err := pluginapi.BuildTLSConfig(cfg.CACertPEM)
	if err != nil {
		return nil, &APIError{Kind: ErrorKindValidation, Message: err.Error()}
	}
	if tlsCfg == nil {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	tlsCfg.ServerName = cfg.BaseURL.Hostname()

	dialer := &net.Dialer{Timeout: owaDialTimeout, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		TLSClientConfig:     tlsCfg,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConns:        8,
		IdleConnTimeout:     60 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if cfg.ResolveIP != "" {
				_, port, splitErr := net.SplitHostPort(addr)
				if splitErr != nil {
					port = "443"
					if strings.EqualFold(cfg.BaseURL.Scheme, "http") {
						port = "80"
					}
				}
				addr = net.JoinHostPort(cfg.ResolveIP, port)
			}
			return dialer.DialContext(ctx, network, addr)
		},
	}
	if cfg.BypassProxy {
		tr.Proxy = nil
	} else {
		tr.Proxy = http.ProxyFromEnvironment
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeoutSeconds * time.Second
	}
	c := &OWAClient{
		cfg:       cfg,
		transport: tr,
		jar:       jar,
		http: &http.Client{
			Timeout:   timeout,
			Jar:       jar,
			Transport: ntlmssp.Negotiator{RoundTripper: tr},
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				// Handle 302 languageselection explicitly and never follow cross-host redirects.
				return http.ErrUseLastResponse
			},
		},
	}
	return c, nil
}

// Close releases idle network connections held by the underlying HTTP transport.
func (c *OWAClient) Close() {
	if c != nil && c.transport != nil {
		c.transport.CloseIdleConnections()
	}
}

func (c *OWAClient) canaryLocked() string {
	if c.jar == nil {
		return ""
	}
	u := *c.cfg.BaseURL
	u.Path = "/owa/"
	for _, ck := range c.jar.Cookies(&u) {
		if ck.Name == owaCanaryCookieName && strings.TrimSpace(ck.Value) != "" {
			return ck.Value
		}
	}
	return ""
}

func (c *OWAClient) resetSessionLocked() {
	jar, err := cookiejar.New(nil)
	if err == nil {
		c.jar = jar
		c.http.Jar = jar
	}
}

func (c *OWAClient) endpointURL(pathAndQuery string) string {
	base := strings.TrimRight(c.cfg.BaseURL.String(), "/")
	if !strings.HasPrefix(pathAndQuery, "/") {
		pathAndQuery = "/" + pathAndQuery
	}
	return base + pathAndQuery
}

func (c *OWAClient) doRaw(ctx context.Context, method, pathAndQuery string, body []byte, headers map[string]string, retry401 bool) (int, []byte, error) {
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpointURL(pathAndQuery), bodyReader)
	if err != nil {
		return 0, nil, &APIError{Kind: ErrorKindUpstream, Message: "не удалось сформировать HTTP-запрос OWA"}
	}
	if body != nil {
		bodyCopy := bytes.Clone(body)
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(bodyCopy)), nil
		}
		req.ContentLength = int64(len(bodyCopy))
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.SetBasicAuth(c.cfg.Username, c.cfg.Password)

	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return 0, nil, err
		}
		return 0, nil, &APIError{Kind: ErrorKindUpstream, Message: "ошибка соединения с OWA"}
	}
	defer resp.Body.Close()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxServiceRespBytes+1))
	if readErr != nil {
		return resp.StatusCode, nil, &APIError{Kind: ErrorKindUpstream, StatusCode: resp.StatusCode, Message: "ошибка чтения ответа OWA"}
	}
	if len(raw) > maxServiceRespBytes {
		return resp.StatusCode, nil, &APIError{Kind: ErrorKindLimit, StatusCode: resp.StatusCode, Message: "ответ OWA превышает допустимый размер"}
	}
	if resp.StatusCode == http.StatusUnauthorized && retry401 {
		// Exchange frontends behind load balancers occasionally drop NTLM before the challenge step.
		return c.doRaw(ctx, method, pathAndQuery, body, headers, false)
	}
	return resp.StatusCode, raw, nil
}

func (c *OWAClient) loginLocked(ctx context.Context) error {
	code, _, err := c.doRaw(ctx, http.MethodGet, "/owa/", nil, nil, true)
	if err != nil {
		return err
	}
	if code == http.StatusFound {
		if _, _, err := c.doRaw(ctx, http.MethodGet, "/owa/languageselection.aspx", nil, nil, true); err != nil {
			return err
		}
		form := url.Values{
			"destination":             {""},
			"localeName":              {c.cfg.Locale},
			"tzid":                    {c.cfg.Timezone},
			"saveLanguageAndTimezone": {"1"},
			owaCanaryCookieName:       {c.canaryLocked()},
		}
		_, _, err = c.doRaw(ctx, http.MethodPost, "/owa/lang.owa", []byte(form.Encode()), map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, true)
		if err != nil {
			return err
		}
		code, _, err = c.doRaw(ctx, http.MethodGet, "/owa/", nil, nil, true)
		if err != nil {
			return err
		}
	}
	if code != http.StatusOK || c.canaryLocked() == "" {
		kind := ErrorKindUpstream
		if code == http.StatusUnauthorized || code == http.StatusForbidden {
			kind = ErrorKindAuth
		}
		return &APIError{Kind: kind, StatusCode: code, Message: "не удалось открыть сессию OWA и получить X-OWA-CANARY"}
	}
	return nil
}

func (c *OWAClient) ensureCanary(ctx context.Context) (string, error) {
	c.sessionMu.Lock()
	defer c.sessionMu.Unlock()
	if canary := c.canaryLocked(); canary != "" {
		return canary, nil
	}
	if err := c.loginLocked(ctx); err != nil {
		return "", err
	}
	return c.canaryLocked(), nil
}

func (c *OWAClient) serviceCall(ctx context.Context, action string, body map[string]any) (map[string]any, error) {
	return c.serviceCallAttempt(ctx, action, body, true)
}

func (c *OWAClient) serviceCallAttempt(ctx context.Context, action string, body map[string]any, retrySession bool) (map[string]any, error) {
	canary, err := c.ensureCanary(ctx)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"__type": action + "JsonRequest:#Exchange",
		"Header": map[string]any{
			"__type":               "JsonRequestHeaders:#Exchange",
			"RequestServerVersion": owaRequestServerVer,
			"TimeZoneContext": map[string]any{
				"__type": "TimeZoneContext:#Exchange",
				"TimeZoneDefinition": map[string]any{
					"__type": "TimeZoneDefinitionType:#Exchange",
					"Id":     c.cfg.Timezone,
				},
			},
		},
		"Body": body,
	}
	reqBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal owa request: %w", err)
	}
	code, raw, err := c.doRaw(ctx, http.MethodPost, "/owa/service.svc?action="+url.QueryEscape(action), reqBytes, map[string]string{
		"Action":              action,
		owaCanaryCookieName:   canary,
		"Content-Type":        "application/json; charset=UTF-8",
		"X-Requested-With":    owaHeaderXRequestedBy,
	}, true)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		if retrySession && isSessionExpiredStatus(code) {
			c.sessionMu.Lock()
			c.resetSessionLocked()
			loginErr := c.loginLocked(ctx)
			c.sessionMu.Unlock()
			if loginErr != nil {
				return nil, loginErr
			}
			return c.serviceCallAttempt(ctx, action, body, false)
		}
		kind := ErrorKindUpstream
		if code == http.StatusUnauthorized || code == http.StatusForbidden {
			kind = ErrorKindAuth
		}
		return nil, &APIError{Kind: kind, StatusCode: code, Message: fmt.Sprintf("OWA action %s вернул HTTP %d", action, code)}
	}

	var env struct {
		Body struct {
			ResponseMessages struct {
				Items []map[string]any `json:"Items"`
			} `json:"ResponseMessages"`
		} `json:"Body"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || len(env.Body.ResponseMessages.Items) == 0 {
		return nil, &APIError{Kind: ErrorKindUpstream, StatusCode: code, Message: fmt.Sprintf("некорректный JSON-ответ OWA для %s", action)}
	}
	item := env.Body.ResponseMessages.Items[0]
	if asString(item["ResponseClass"]) != "Success" {
		msg := asString(item["MessageText"])
		if msg == "" {
			msg = asString(item["ResponseCode"])
		}
		if msg == "" {
			msg = "неизвестная ошибка Exchange"
		}
		kind := ErrorKindUpstream
		if strings.Contains(strings.ToLower(asString(item["ResponseCode"])), "notfound") {
			kind = ErrorKindNotFound
		}
		return nil, &APIError{Kind: kind, Message: fmt.Sprintf("%s: %s", action, sanitizeInlineText(msg, 300))}
	}
	return item, nil
}

func isSessionExpiredStatus(code int) bool {
	return code == http.StatusFound || code == http.StatusUnauthorized || code == 440 || code == 449
}

// ListFolders returns mailbox folders filtered by Config.AllowedFolders.
func (c *OWAClient) ListFolders(ctx context.Context) ([]Folder, error) {
	all, err := c.listAllFolders(ctx)
	if err != nil {
		return nil, err
	}
	if len(c.cfg.AllowedFolders) == 0 {
		return all, nil
	}
	out := make([]Folder, 0, len(all))
	for _, f := range all {
		if c.cfg.FolderAllowed(f.Name) || c.cfg.FolderAllowed(f.ID) {
			out = append(out, f)
		}
	}
	return out, nil
}

func (c *OWAClient) listAllFolders(ctx context.Context) ([]Folder, error) {
	msg, err := c.serviceCall(ctx, "FindFolder", map[string]any{
		"__type":          "FindFolderRequest:#Exchange",
		"FolderShape":     map[string]any{"__type": "FolderResponseShape:#Exchange", "BaseShape": "Default"},
		"ParentFolderIds": []any{map[string]any{"__type": "DistinguishedFolderId:#Exchange", "Id": "msgfolderroot"}},
		"Traversal":       "Deep",
		"Paging": map[string]any{
			"__type":             "IndexedPageView:#Exchange",
			"BasePoint":          "Beginning",
			"Offset":             0,
			"MaxEntriesReturned": maxFoldersLimit,
		},
	})
	if err != nil {
		return nil, err
	}
	root := asMap(msg["RootFolder"])
	rawFolders := asSlice(root["Folders"])
	out := make([]Folder, 0, len(rawFolders))
	for _, rf := range rawFolders {
		fm := asMap(rf)
		fid := asString(asMap(fm["FolderId"])["Id"])
		if fid == "" {
			continue
		}
		out = append(out, Folder{
			ID:     fid,
			Name:   sanitizeInlineText(asString(fm["DisplayName"]), 200),
			Total:  asInt(fm["TotalCount"]),
			Unread: asInt(fm["UnreadCount"]),
		})
	}
	return out, nil
}

func (c *OWAClient) resolveFolderRef(ctx context.Context, name string) (map[string]any, error) {
	folder := strings.TrimSpace(name)
	if folder == "" {
		folder = "inbox"
	}
	if !c.cfg.FolderAllowed(folder) {
		return nil, &APIError{Kind: ErrorKindForbidden, Message: fmt.Sprintf("папка %q не входит в allowed_folders", folder)}
	}
	lower := strings.ToLower(folder)
	if _, ok := DistinguishedFolderIDs[lower]; ok {
		return map[string]any{"__type": "DistinguishedFolderId:#Exchange", "Id": lower}, nil
	}
	folders, err := c.listAllFolders(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range folders {
		if strings.EqualFold(f.Name, folder) || f.ID == folder {
			return map[string]any{"__type": "FolderId:#Exchange", "Id": f.ID}, nil
		}
	}
	return nil, &APIError{Kind: ErrorKindNotFound, Message: fmt.Sprintf("папка %q не найдена", folder)}
}

// ListRecent returns the most recent messages in folder sorted by DateTimeReceived descending.
func (c *OWAClient) ListRecent(ctx context.Context, folder string, limit, offset int) ([]MessageSummary, error) {
	return c.findMessages(ctx, folder, "", "", limit, offset)
}

// SearchMessages searches messages in folder by substring on Subject (default) or From.
func (c *OWAClient) SearchMessages(ctx context.Context, folder, query, searchIn string, limit int) ([]MessageSummary, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "поисковый запрос query не может быть пустым"}
	}
	return c.findMessages(ctx, folder, q, searchIn, limit, 0)
}

func (c *OWAClient) findMessages(ctx context.Context, folder, query, searchIn string, limit, offset int) ([]MessageSummary, error) {
	if limit <= 0 {
		limit = defaultRecentLimit
	}
	if limit > maxRecentLimit {
		limit = maxRecentLimit
	}
	if offset < 0 {
		offset = 0
	}
	ref, err := c.resolveFolderRef(ctx, folder)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"__type": "FindItemRequest:#Exchange",
		"ItemShape": map[string]any{
			"__type":    "ItemResponseShape:#Exchange",
			"BaseShape": "IdOnly",
			"AdditionalProperties": []any{
				owaProp("Subject"),
				owaProp("DateTimeReceived"),
				owaProp("From"),
				owaProp("HasAttachments"),
				owaProp("IsRead"),
				owaProp("ConversationId"),
			},
		},
		"ParentFolderIds": []any{ref},
		"Traversal":       "Shallow",
		"Paging": map[string]any{
			"__type":             "IndexedPageView:#Exchange",
			"BasePoint":          "Beginning",
			"Offset":             offset,
			"MaxEntriesReturned": limit,
		},
		"SortOrder": []any{
			map[string]any{
				"__type": "SortResults:#Exchange",
				"Order":  "Descending",
				"Path":   owaProp("DateTimeReceived"),
			},
		},
	}
	if query != "" {
		propURI := "Subject"
		switch strings.ToLower(strings.TrimSpace(searchIn)) {
		case "", "subject":
			propURI = "Subject"
		case "from":
			propURI = "From"
		default:
			return nil, &APIError{Kind: ErrorKindValidation, Message: "search_in поддерживает значения subject или from"}
		}
		body["Restriction"] = map[string]any{
			"__type": "RestrictionType:#Exchange",
			"Item": map[string]any{
				"__type":                "Contains:#Exchange",
				"ContainmentMode":       "Substring",
				"ContainmentComparison": "IgnoreCase",
				"Item":                  owaProp(propURI),
				"Constant":              map[string]any{"__type": "Constant:#Exchange", "Value": query},
			},
		}
	}
	msg, err := c.serviceCall(ctx, "FindItem", body)
	if err != nil {
		return nil, err
	}
	return decodeMessageSummaries(asSlice(asMap(msg["RootFolder"])["Items"])), nil
}

// GetMessage retrieves one message in plain-text format along with attachment metadata.
func (c *OWAClient) GetMessage(ctx context.Context, itemID string) (MessageDetail, error) {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return MessageDetail{}, &APIError{Kind: ErrorKindValidation, Message: "item_id не может быть пустым"}
	}
	msg, err := c.serviceCall(ctx, "GetItem", map[string]any{
		"__type": "GetItemRequest:#Exchange",
		"ItemShape": map[string]any{
			"__type": "ItemResponseShape:#Exchange", "BaseShape": "Default", "BodyType": "Text",
			"AdditionalProperties": []any{
				owaProp("ToRecipients"), owaProp("CcRecipients"), owaProp("DateTimeReceived"),
				owaProp("Attachments"), owaProp("Body"), owaProp("ConversationId"),
			},
		},
		"ItemIds": []any{map[string]any{"__type": "ItemId:#Exchange", "Id": id}},
	})
	if err != nil {
		return MessageDetail{}, err
	}
	items := asSlice(msg["Items"])
	if len(items) == 0 {
		return MessageDetail{}, &APIError{Kind: ErrorKindNotFound, Message: "письмо не найдено"}
	}
	return decodeMessageDetail(asMap(items[0]), id, c.cfg.MaxBodyBytes), nil
}

// ListCalendar returns expanded calendar appointments in [startDate, endDate] (YYYY-MM-DD).
func (c *OWAClient) ListCalendar(ctx context.Context, startDate, endDate string) ([]CalendarEvent, error) {
	startT, err := time.Parse("2006-01-02", strings.TrimSpace(startDate))
	if err != nil {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "start_date должен быть в формате YYYY-MM-DD"}
	}
	endT, err := time.Parse("2006-01-02", strings.TrimSpace(endDate))
	if err != nil {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "end_date должен быть в формате YYYY-MM-DD"}
	}
	if endT.Before(startT) {
		return nil, &APIError{Kind: ErrorKindValidation, Message: "end_date не может быть раньше start_date"}
	}
	if endT.Sub(startT) > MaxCalendarWindowDays*24*time.Hour {
		return nil, &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("период календаря не может превышать %d дней", MaxCalendarWindowDays)}
	}
	msg, err := c.serviceCall(ctx, "FindItem", map[string]any{
		"__type": "FindItemRequest:#Exchange",
		"ItemShape": map[string]any{
			"__type": "ItemResponseShape:#Exchange", "BaseShape": "IdOnly",
			"AdditionalProperties": []any{
				owaProp("Subject"), owaProp("Start"), owaProp("End"), owaProp("Organizer"),
				owaProp("Location"), owaProp("IsCancelled"), owaProp("MyResponseType"),
			},
		},
		"ParentFolderIds": []any{map[string]any{"__type": "DistinguishedFolderId:#Exchange", "Id": "calendar"}},
		"Traversal":       "Shallow",
		"Paging": map[string]any{
			"__type":    "CalendarPageView:#Exchange",
			"StartDate": startT.Format("2006-01-02") + "T00:00:00",
			"EndDate":   endT.Format("2006-01-02") + "T23:59:59",
		},
	})
	if err != nil {
		return nil, err
	}
	return decodeCalendarEvents(asSlice(asMap(msg["RootFolder"])["Items"])), nil
}
