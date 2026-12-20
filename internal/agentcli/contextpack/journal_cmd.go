package contextpack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"vernier/internal/agentcli/deskclient"
)

type JournalListOptions struct {
	Pinned bool
	Kind   string
	Date   string
	From   string
	To     string
	Limit  int
}

type JournalSearchOptions struct {
	Pinned    bool
	Kind      string
	QueryFlag string
	Limit     int
	QueryArgs []string
}

func RunJournalList(ctx context.Context, c deskclient.Client, opts JournalListOptions) (deskclient.Object, error) {
	if opts.Limit < 0 {
		return nil, errors.New("значение -limit должно быть >= 0")
	}
	var out object
	err := c.FetchJournal(ctx, "/api/agent/coordinator/journal", deskclient.JournalQueryParams{
		Pinned: opts.Pinned, Kind: opts.Kind, Date: opts.Date, From: opts.From, To: opts.To, Limit: opts.Limit,
	}, &out)
	return out, err
}

func RunJournalShow(ctx context.Context, c deskclient.Client, idFlag int64, idArg string) (deskclient.Object, error) {
	idArg = strings.TrimSpace(idArg)
	var id int64
	switch {
	case idFlag > 0 && idArg == "":
		id = idFlag
	case idFlag == 0 && idArg != "":
		parsed, err := strconv.ParseInt(idArg, 10, 64)
		if err != nil || parsed <= 0 {
			return nil, errors.New("использование: vrn agent journal show <ID>")
		}
		id = parsed
	default:
		return nil, errors.New("использование: vrn agent journal show <ID>")
	}
	var out object
	if err := c.Request(ctx, http.MethodGet, fmt.Sprintf("/api/agent/coordinator/journal/%d", id), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func RunJournalSearch(ctx context.Context, c deskclient.Client, opts JournalSearchOptions) (deskclient.Object, error) {
	if opts.Limit < 0 {
		return nil, errors.New("значение -limit должно быть >= 0")
	}
	q := strings.TrimSpace(opts.QueryFlag)
	if q == "" {
		q = strings.TrimSpace(strings.Join(opts.QueryArgs, " "))
	} else if len(opts.QueryArgs) > 0 {
		q = strings.TrimSpace(q + " " + strings.Join(opts.QueryArgs, " "))
	}
	if q == "" {
		return nil, errors.New("укажите поисковый запрос: vrn agent journal search <QUERY>")
	}
	var out object
	err := c.FetchJournal(ctx, "/api/agent/coordinator/journal", deskclient.JournalQueryParams{
		Pinned: opts.Pinned, Kind: opts.Kind, Query: q, Limit: opts.Limit,
	}, &out)
	return out, err
}

type journalExportEntry struct {
	ID              int64          `json:"id"`
	EntryDate       string         `json:"entry_date"`
	Kind            string         `json:"kind"`
	Title           string         `json:"title"`
	BodyMarkdown    string         `json:"body_markdown"`
	FactsJSON       map[string]any `json:"facts_json,omitempty"`
	RefsJSON        []string       `json:"refs_json,omitempty"`
	SkillSHA        string         `json:"skill_sha,omitempty"`
	TurnID          *int64         `json:"turn_id,omitempty"`
	Confidentiality string         `json:"confidentiality"`
	Pinned          bool           `json:"pinned"`
	CreatedAt       string         `json:"created_at"`
}

type journalExportResponse struct {
	Entries []journalExportEntry `json:"entries"`
	Total   int                  `json:"total"`
}

// RunOperatorJournalExport exports Coordinator Journal entries as Markdown or JSON (operator-only).
func RunOperatorJournalExport(ctx context.Context, port int, args []string, out io.Writer) error {
	f := deskclient.Flags("journal export")
	pinned := f.Bool("pinned", false, "")
	kind := f.String("kind", "", "")
	date := f.String("date", "", "")
	from := f.String("from", "", "")
	to := f.String("to", "", "")
	query := f.String("q", "", "")
	limit := f.Int("limit", 200, "")
	format := f.String("format", "md", "")
	outPath := f.String("out", "", "")
	if err := f.Parse(deskclient.NormalizeLegacySubFlags(args)); err != nil || f.NArg() != 0 {
		return errors.New("использование: vrn journal export [-date YYYY-MM-DD] [-from YYYY-MM-DD] [-to YYYY-MM-DD] [-kind KIND] [-pinned] [-q QUERY] [-limit N] [-format md|json] [-out PATH]")
	}
	fmtName := strings.ToLower(strings.TrimSpace(*format))
	if fmtName != "md" && fmtName != "markdown" && fmtName != "json" {
		return fmt.Errorf("неподдерживаемый формат экспорта %q (разрешены: md, json)", *format)
	}
	c := deskclient.LocalWithActor(port, "operator")
	defer c.HTTP.CloseIdleConnections()

	var resp journalExportResponse
	if err := c.FetchJournal(ctx, "/api/coordinator/journal", deskclient.JournalQueryParams{
		Pinned: *pinned, Kind: *kind, Query: *query, Date: *date, From: *from, To: *to, Limit: *limit,
	}, &resp); err != nil {
		return err
	}
	var payload []byte
	var err error
	if fmtName == "json" {
		payload, err = json.MarshalIndent(resp, "", "  ")
		if err != nil {
			return err
		}
		payload = append(payload, '\n')
	} else {
		payload = []byte(renderJournalExportMarkdown(resp.Entries))
	}
	if dst := strings.TrimSpace(*outPath); dst != "" {
		if err := writeJournalExportFile0600(dst, payload); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(object{"exported": len(resp.Entries), "format": fmtName, "path": dst})
	}
	_, err = out.Write(payload)
	return err
}

func renderJournalExportMarkdown(entries []journalExportEntry) string {
	var b strings.Builder
	b.WriteString("# Дневник Координатора — экспорт\n\n")
	if len(entries) == 0 {
		b.WriteString("_Записей не найдено._\n")
		return b.String()
	}
	curDay := ""
	for _, e := range entries {
		if e.EntryDate != curDay {
			curDay = e.EntryDate
			fmt.Fprintf(&b, "## %s\n\n", curDay)
		}
		pinTag := ""
		if e.Pinned {
			pinTag = " [PINNED]"
		}
		fmt.Fprintf(&b, "### [%s] %s%s\n\n", e.Kind, e.Title, pinTag)
		meta := []string{fmt.Sprintf("id=%d", e.ID), "confidentiality=" + e.Confidentiality}
		if e.SkillSHA != "" {
			meta = append(meta, "skill="+e.SkillSHA[:min(12, len(e.SkillSHA))])
		}
		if len(e.RefsJSON) > 0 {
			meta = append(meta, "refs="+strings.Join(e.RefsJSON, ", "))
		}
		fmt.Fprintf(&b, "- %s\n\n%s\n\n", strings.Join(meta, " · "), strings.TrimSpace(e.BodyMarkdown))
	}
	return b.String()
}

func writeJournalExportFile0600(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".vrn-journal-export-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
