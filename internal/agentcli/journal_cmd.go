package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func init() {
	passthroughCommandHelp["journal"] = `Использование:
  vrn agent journal list [-pinned] [-kind KIND] [-date YYYY-MM-DD] [-from YYYY-MM-DD] [-to YYYY-MM-DD] [-limit N]
  vrn agent journal show <ID>
  vrn agent journal search <QUERY> [-pinned] [-kind KIND] [-limit N]

Read-only доступ агента к публичным записям Дневника Координатора.

Подкоманды:
  list               Список записей дневника (опционально -pinned, -kind, -date, -from, -to, -limit)
  show <ID>          Показать одну запись дневника по идентификатору
  search <QUERY>     Полнотекстовый поиск по записям и ссылкам дневника`

	if !slices.Contains(publicAgentCommands, "journal") {
		publicAgentCommands = append(publicAgentCommands, "journal")
	}
}

func (c client) journalCommand(ctx context.Context, args []string) (object, error) {
	if len(args) == 0 {
		return nil, errors.New("укажите подкоманду journal: list, show <ID> или search <QUERY>")
	}
	sub, tail := strings.ToLower(strings.TrimSpace(args[0])), args[1:]
	switch sub {
	case "list":
		return c.journalListCommand(ctx, tail)
	case "show":
		id, err := parseSinglePositiveID("journal show", tail, nil)
		if err != nil {
			return nil, errors.New("использование: vrn agent journal show <ID>")
		}
		var out object
		if err := c.request(ctx, http.MethodGet, fmt.Sprintf("/api/agent/coordinator/journal/%d", id), nil, &out); err != nil {
			return nil, err
		}
		return out, nil
	case "search":
		return c.journalSearchCommand(ctx, tail)
	default:
		return nil, fmt.Errorf("неизвестная подкоманда journal %q (доступны только read-only: list, show, search)", sub)
	}
}

func (c client) journalListCommand(ctx context.Context, args []string) (object, error) {
	f := flags("journal list")
	pinned := f.Bool("pinned", false, "")
	kind := f.String("kind", "", "")
	date := f.String("date", "", "")
	from := f.String("from", "", "")
	to := f.String("to", "", "")
	limit := f.Int("limit", 0, "")
	if err := f.Parse(normalizeLegacySubFlags(args)); err != nil || f.NArg() != 0 {
		return nil, errors.New("использование: vrn agent journal list [-pinned] [-kind KIND] [-date YYYY-MM-DD] [-from YYYY-MM-DD] [-to YYYY-MM-DD] [-limit N]")
	}
	if *limit < 0 {
		return nil, errors.New("значение -limit должно быть >= 0")
	}
	var out object
	err := c.fetchJournal(ctx, "/api/agent/coordinator/journal", journalQueryParams{
		Pinned: *pinned, Kind: *kind, Date: *date, From: *from, To: *to, Limit: *limit,
	}, &out)
	return out, err
}

func (c client) journalSearchCommand(ctx context.Context, args []string) (object, error) {
	pinned, kind, queryFlag, limit, pos, err := parseJournalSearchArgs(args)
	if err != nil {
		return nil, errors.New("использование: vrn agent journal search <QUERY> [-pinned] [-kind KIND] [-limit N]")
	}
	if limit < 0 {
		return nil, errors.New("значение -limit должно быть >= 0")
	}
	q := strings.TrimSpace(queryFlag)
	if q == "" {
		q = strings.TrimSpace(strings.Join(pos, " "))
	} else if len(pos) > 0 {
		q = strings.TrimSpace(q + " " + strings.Join(pos, " "))
	}
	if q == "" {
		return nil, errors.New("укажите поисковый запрос: vrn agent journal search <QUERY>")
	}
	var out object
	err = c.fetchJournal(ctx, "/api/agent/coordinator/journal", journalQueryParams{
		Pinned: pinned, Kind: kind, Query: q, Limit: limit,
	}, &out)
	return out, err
}

func parseJournalSearchArgs(args []string) (pinned bool, kind, q string, limit int, pos []string, err error) {
	f := flags("journal search")
	pFlag := f.Bool("pinned", false, "")
	kFlag := f.String("kind", "", "")
	qFlag := f.String("q", "", "")
	lFlag := f.Int("limit", 0, "")
	norm := normalizeLegacySubFlags(args)
	for i := 0; i < len(norm); i++ {
		arg := norm[i]
		switch {
		case arg == "-pinned" || strings.HasPrefix(arg, "-pinned="):
			if err = f.Parse([]string{arg}); err != nil {
				return
			}
		case arg == "-kind" || arg == "-q" || arg == "-limit":
			if i+1 >= len(norm) {
				err = errors.New("missing flag value")
				return
			}
			if err = f.Parse(norm[i : i+2]); err != nil {
				return
			}
			i++
		case strings.HasPrefix(arg, "-kind=") || strings.HasPrefix(arg, "-q=") || strings.HasPrefix(arg, "-limit="):
			if err = f.Parse([]string{arg}); err != nil {
				return
			}
		case strings.HasPrefix(arg, "-"):
			err = fmt.Errorf("unknown flag %s", arg)
			return
		default:
			pos = append(pos, arg)
		}
	}
	return *pFlag, *kFlag, *qFlag, *lFlag, pos, nil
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
	f := flags("journal export")
	pinned := f.Bool("pinned", false, "")
	kind := f.String("kind", "", "")
	date := f.String("date", "", "")
	from := f.String("from", "", "")
	to := f.String("to", "", "")
	query := f.String("q", "", "")
	limit := f.Int("limit", 200, "")
	format := f.String("format", "md", "")
	outPath := f.String("out", "", "")
	if err := f.Parse(normalizeLegacySubFlags(args)); err != nil || f.NArg() != 0 {
		return errors.New("использование: vrn journal export [-date YYYY-MM-DD] [-from YYYY-MM-DD] [-to YYYY-MM-DD] [-kind KIND] [-pinned] [-q QUERY] [-limit N] [-format md|json] [-out PATH]")
	}
	fmtName := strings.ToLower(strings.TrimSpace(*format))
	if fmtName != "md" && fmtName != "markdown" && fmtName != "json" {
		return fmt.Errorf("неподдерживаемый формат экспорта %q (разрешены: md, json)", *format)
	}
	c := localWithActor(port, "operator")
	defer c.http.CloseIdleConnections()

	var resp journalExportResponse
	if err := c.fetchJournal(ctx, "/api/coordinator/journal", journalQueryParams{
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
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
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
