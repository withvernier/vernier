package confluence

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Space represents a Confluence space descriptor.
type Space struct {
	Key  string `json:"key"`
	Name string `json:"name,omitempty"`
}

// User represents a Confluence Server/DC user actor.
type User struct {
	Username    string `json:"username,omitempty"`
	UserKey     string `json:"userKey,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	Type        string `json:"type,omitempty"`
}

// Version represents a Confluence content version block.
type Version struct {
	Number  int    `json:"number"`
	When    string `json:"when,omitempty"`
	By      *User  `json:"by,omitempty"`
	Message string `json:"message,omitempty"`
}

// StorageBody holds Confluence storage-format XHTML.
type StorageBody struct {
	Value          string `json:"value"`
	Representation string `json:"representation,omitempty"`
}

// ContentBody wraps the storage representation returned by REST v1.
type ContentBody struct {
	Storage *StorageBody `json:"storage,omitempty"`
}

// ContentLinks holds relative links returned by Confluence REST v1.
type ContentLinks struct {
	WebUI string `json:"webui,omitempty"`
	Self  string `json:"self,omitempty"`
}

// ContentHistory holds creation/last-updated timestamps.
type ContentHistory struct {
	CreatedDate string   `json:"createdDate,omitempty"`
	CreatedBy   *User    `json:"createdBy,omitempty"`
	LastUpdated *Version `json:"lastUpdated,omitempty"`
}

// Content represents a Confluence page or comment returned by REST v1.
type Content struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Status    string          `json:"status,omitempty"`
	Title     string          `json:"title,omitempty"`
	Space     *Space          `json:"space,omitempty"`
	Version   *Version        `json:"version,omitempty"`
	History   *ContentHistory `json:"history,omitempty"`
	Ancestors []Content       `json:"ancestors,omitempty"`
	Body      *ContentBody    `json:"body,omitempty"`
	Links     *ContentLinks   `json:"_links,omitempty"`
}

// SpaceKey returns the page's space key or "".
func (c Content) SpaceKey() string {
	if c.Space == nil {
		return ""
	}
	return strings.TrimSpace(c.Space.Key)
}

// UpdatedAt returns the best available update timestamp for c.
func (c Content) UpdatedAt() string {
	if c.Version != nil && strings.TrimSpace(c.Version.When) != "" {
		return strings.TrimSpace(c.Version.When)
	}
	if c.History != nil && c.History.LastUpdated != nil && strings.TrimSpace(c.History.LastUpdated.When) != "" {
		return strings.TrimSpace(c.History.LastUpdated.When)
	}
	if c.History != nil {
		return strings.TrimSpace(c.History.CreatedDate)
	}
	return ""
}

// AuthorLabel returns a human-readable author label for c.
func (c Content) AuthorLabel() string {
	var u *User
	if c.Version != nil && c.Version.By != nil {
		u = c.Version.By
	} else if c.History != nil && c.History.LastUpdated != nil && c.History.LastUpdated.By != nil {
		u = c.History.LastUpdated.By
	} else if c.History != nil && c.History.CreatedBy != nil {
		u = c.History.CreatedBy
	}
	if u == nil {
		return "Confluence User"
	}
	for _, cand := range []string{u.DisplayName, u.Username, u.UserKey} {
		if trimmed := strings.TrimSpace(cand); trimmed != "" {
			return trimmed
		}
	}
	return "Confluence User"
}

// StorageHTML returns the raw storage XHTML value or "".
func (c Content) StorageHTML() string {
	if c.Body == nil || c.Body.Storage == nil {
		return ""
	}
	return c.Body.Storage.Value
}

// ContentListResponse represents paginated REST v1 content results.
type ContentListResponse struct {
	Results []Content `json:"results"`
	Start   int       `json:"start"`
	Limit   int       `json:"limit"`
	Size    int       `json:"size"`
}

// CreatePageRequest configures POST /rest/api/content for a new page.
type CreatePageRequest struct {
	SpaceKey    string
	Title       string
	Body        string
	ParentID    string
	RawStorage  bool
}

// UpdatePageRequest configures PUT /rest/api/content/{id}.
type UpdatePageRequest struct {
	Title          string
	Body           string
	VersionNumber  int
	VersionMessage string
	RawStorage     bool
}

// SearchCQL queries GET /rest/api/content/search?cql=...
func (c *Client) SearchCQL(ctx context.Context, cql string, start, limit int) (ContentListResponse, error) {
	if err := validateText(cql, "cql", 1024, false); err != nil {
		return ContentListResponse{}, err
	}
	q := url.Values{}
	q.Set("cql", strings.TrimSpace(cql))
	q.Set("expand", "space,version,history.lastUpdated,body.storage")
	if start > 0 {
		q.Set("start", strconv.Itoa(start))
	}
	q.Set("limit", strconv.Itoa(clampLimit(limit, 25)))
	endpoint := c.base + "/rest/api/content/search?" + q.Encode()
	return c.fetchContentList(ctx, endpoint)
}

// ListPages fetches pages in a space (or across spaces if spaceKey is empty).
func (c *Client) ListPages(ctx context.Context, spaceKey string, start, limit int) (ContentListResponse, error) {
	q := url.Values{}
	q.Set("type", "page")
	q.Set("status", "current")
	q.Set("expand", "space,version,history.lastUpdated")
	if sk := strings.TrimSpace(spaceKey); sk != "" {
		if !ValidSpaceKey(sk) {
			return ContentListResponse{}, &APIError{Kind: ErrorKindValidation, Message: "некорректный ключ пространства Confluence"}
		}
		q.Set("spaceKey", sk)
	}
	if start > 0 {
		q.Set("start", strconv.Itoa(start))
	}
	q.Set("limit", strconv.Itoa(clampLimit(limit, 30)))
	endpoint := c.base + "/rest/api/content?" + q.Encode()
	return c.fetchContentList(ctx, endpoint)
}

// GetPage fetches one Confluence page with body.storage, space, version, and ancestors.
func (c *Client) GetPage(ctx context.Context, pageID string) (Content, error) {
	id := strings.TrimSpace(pageID)
	if !ValidContentID(id) {
		return Content{}, &APIError{Kind: ErrorKindValidation, Message: "некорректный идентификатор страницы Confluence"}
	}
	endpoint := fmt.Sprintf("%s/rest/api/content/%s?expand=space,version,ancestors,body.storage,history.lastUpdated", c.base, url.PathEscape(id))
	data, _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, []int{http.StatusOK}, maxResponseBytes, false)
	if err != nil {
		return Content{}, err
	}
	var item Content
	if err := json.Unmarshal(data, &item); err != nil || !ValidContentID(item.ID) {
		return Content{}, &APIError{Kind: ErrorKindHTTP, Message: "не удалось разобрать страницу Confluence"}
	}
	return item, nil
}

// ListChildren fetches direct child pages of pageID.
func (c *Client) ListChildren(ctx context.Context, pageID string, start, limit int) (ContentListResponse, error) {
	id := strings.TrimSpace(pageID)
	if !ValidContentID(id) {
		return ContentListResponse{}, &APIError{Kind: ErrorKindValidation, Message: "некорректный идентификатор страницы Confluence"}
	}
	q := url.Values{}
	q.Set("expand", "space,version,history.lastUpdated")
	if start > 0 {
		q.Set("start", strconv.Itoa(start))
	}
	q.Set("limit", strconv.Itoa(clampLimit(limit, 50)))
	endpoint := fmt.Sprintf("%s/rest/api/content/%s/child/page?%s", c.base, url.PathEscape(id), q.Encode())
	return c.fetchContentList(ctx, endpoint)
}

// ListComments fetches comments on pageID.
func (c *Client) ListComments(ctx context.Context, pageID string, start, limit int) (ContentListResponse, error) {
	id := strings.TrimSpace(pageID)
	if !ValidContentID(id) {
		return ContentListResponse{}, &APIError{Kind: ErrorKindValidation, Message: "некорректный идентификатор страницы Confluence"}
	}
	q := url.Values{}
	q.Set("expand", "body.storage,version,history.lastUpdated")
	if start > 0 {
		q.Set("start", strconv.Itoa(start))
	}
	q.Set("limit", strconv.Itoa(clampLimit(limit, 50)))
	endpoint := fmt.Sprintf("%s/rest/api/content/%s/child/comment?%s", c.base, url.PathEscape(id), q.Encode())
	return c.fetchContentList(ctx, endpoint)
}

// CreatePage creates a Confluence page via POST /rest/api/content.
func (c *Client) CreatePage(ctx context.Context, req CreatePageRequest) (Content, error) {
	space := strings.TrimSpace(req.SpaceKey)
	if !ValidSpaceKey(space) {
		return Content{}, &APIError{Kind: ErrorKindValidation, Message: "укажите корректный space_key для создания страницы"}
	}
	if err := validateText(req.Title, "title", maxTitleBytes, false); err != nil {
		return Content{}, err
	}
	if err := validateText(req.Body, "body", maxBodyBytes, true); err != nil {
		return Content{}, err
	}
	storageVal := req.Body
	if !req.RawStorage {
		storageVal = TextToStorageXHTML(req.Body)
	}
	payload := map[string]any{
		"type":  "page",
		"title": strings.TrimSpace(req.Title),
		"space": map[string]string{"key": space},
		"body":  map[string]any{"storage": map[string]string{"value": storageVal, "representation": "storage"}},
	}
	if pid := strings.TrimSpace(req.ParentID); pid != "" {
		if !ValidContentID(pid) {
			return Content{}, &APIError{Kind: ErrorKindValidation, Message: "некорректный parent_id страницы Confluence"}
		}
		payload["ancestors"] = []map[string]string{{"id": pid}}
	}
	endpoint := c.base + "/rest/api/content"
	data, _, err := c.doJSON(ctx, http.MethodPost, endpoint, payload, []int{http.StatusOK, http.StatusCreated}, maxResponseBytes, true)
	if err != nil {
		return Content{}, err
	}
	var created Content
	if err := json.Unmarshal(data, &created); err != nil || !ValidContentID(created.ID) {
		return Content{}, &APIError{
			Kind:       ErrorKindUncertain,
			Uncertain:  true,
			StatusCode: http.StatusOK,
			Message:    "Confluence сообщил о создании страницы, проверьте её ID перед повтором",
		}
	}
	return created, nil
}

// UpdatePage updates a Confluence page via PUT /rest/api/content/{id}.
func (c *Client) UpdatePage(ctx context.Context, pageID string, req UpdatePageRequest) (Content, error) {
	id := strings.TrimSpace(pageID)
	if !ValidContentID(id) {
		return Content{}, &APIError{Kind: ErrorKindValidation, Message: "некорректный идентификатор страницы Confluence"}
	}
	if err := validateText(req.Body, "body", maxBodyBytes, false); err != nil {
		return Content{}, err
	}
	title := strings.TrimSpace(req.Title)
	verNum := req.VersionNumber
	if title == "" || verNum <= 0 {
		existing, err := c.GetPage(ctx, id)
		if err != nil {
			return Content{}, err
		}
		if title == "" {
			title = strings.TrimSpace(existing.Title)
		}
		if verNum <= 0 {
			if existing.Version != nil && existing.Version.Number > 0 {
				verNum = existing.Version.Number + 1
			} else {
				verNum = 2
			}
		}
	}
	if err := validateText(title, "title", maxTitleBytes, false); err != nil {
		return Content{}, err
	}
	storageVal := req.Body
	if !req.RawStorage {
		storageVal = TextToStorageXHTML(req.Body)
	}
	verObj := map[string]any{"number": verNum}
	if msg := strings.TrimSpace(req.VersionMessage); msg != "" {
		verObj["message"] = msg
	}
	payload := map[string]any{
		"id":      id,
		"type":    "page",
		"title":   title,
		"version": verObj,
		"body":    map[string]any{"storage": map[string]string{"value": storageVal, "representation": "storage"}},
	}
	endpoint := fmt.Sprintf("%s/rest/api/content/%s", c.base, url.PathEscape(id))
	data, _, err := c.doJSON(ctx, http.MethodPut, endpoint, payload, []int{http.StatusOK}, maxResponseBytes, true)
	if err != nil {
		return Content{}, err
	}
	var updated Content
	if err := json.Unmarshal(data, &updated); err != nil || !ValidContentID(updated.ID) {
		return Content{}, &APIError{
			Kind:       ErrorKindUncertain,
			Uncertain:  true,
			StatusCode: http.StatusOK,
			Message:    "Confluence сообщил об обновлении страницы, проверьте её версию перед повтором",
		}
	}
	return updated, nil
}

// PostComment publishes a comment onto a Confluence page via POST /rest/api/content.
func (c *Client) PostComment(ctx context.Context, pageID, body string) (Content, error) {
	id := strings.TrimSpace(pageID)
	if !ValidContentID(id) {
		return Content{}, &APIError{Kind: ErrorKindValidation, Message: "некорректный идентификатор страницы Confluence"}
	}
	if err := validateText(body, "body", maxCommentBytes, false); err != nil {
		return Content{}, err
	}
	payload := map[string]any{
		"type":      "comment",
		"container": map[string]string{"id": id, "type": "page"},
		"body":      map[string]any{"storage": map[string]string{"value": TextToStorageXHTML(body), "representation": "storage"}},
	}
	endpoint := c.base + "/rest/api/content"
	data, _, err := c.doJSON(ctx, http.MethodPost, endpoint, payload, []int{http.StatusOK, http.StatusCreated}, maxCommentRespBytes, true)
	if err != nil {
		return Content{}, err
	}
	var created Content
	if err := json.Unmarshal(data, &created); err != nil || !ValidContentID(created.ID) {
		return Content{}, &APIError{
			Kind:       ErrorKindUncertain,
			Uncertain:  true,
			StatusCode: http.StatusOK,
			Message:    "Confluence сообщил о создании комментария, проверьте его ID перед повтором",
		}
	}
	return created, nil
}

func (c *Client) fetchContentList(ctx context.Context, endpoint string) (ContentListResponse, error) {
	data, _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, []int{http.StatusOK}, maxResponseBytes, false)
	if err != nil {
		return ContentListResponse{}, err
	}
	var resp ContentListResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return ContentListResponse{}, &APIError{Kind: ErrorKindHTTP, Message: "не удалось разобрать список контента Confluence"}
	}
	return resp, nil
}

func clampLimit(v, def int) int {
	if v <= 0 {
		return def
	}
	if v > 100 {
		return 100
	}
	return v
}
