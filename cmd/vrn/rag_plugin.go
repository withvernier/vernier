package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"vernier/internal/agentcli"
)

const ragIngestPluginUsage = "использование: vrn rag ingest-plugin <plugin-id> [--prefix PREFIX] [--max-items N] [--title TITLE] [--json]"

var ragPluginIDRe = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,63}$`)

type ragPluginIngestView struct {
	PluginID string `json:"plugin_id,omitempty"`
	Source   *struct {
		SourceKey     string `json:"source_key"`
		Title         string `json:"title"`
		Trust         string `json:"trust"`
		Authority     int    `json:"authority"`
		DocCount      int64  `json:"doc_count"`
		ChunkCount    int64  `json:"chunk_count"`
		EmbeddedCount int64  `json:"embedded_count"`
	} `json:"source,omitempty"`
	IndexedDocs      int    `json:"indexed_docs"`
	IndexedChunks    int    `json:"indexed_chunks"`
	EmbeddedChunks   int    `json:"embedded_chunks"`
	SkippedUnchanged int    `json:"skipped_unchanged"`
	Mode             string `json:"mode"`
	EmbeddingError   string `json:"embedding_error,omitempty"`
}

func validateRAGPluginID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" || strings.HasPrefix(id, "-") {
		return "", errors.New(ragIngestPluginUsage)
	}
	if !ragPluginIDRe.MatchString(id) || strings.Contains(id, "..") {
		return "", fmt.Errorf("некорректный идентификатор плагина %q (ожидается [a-z][a-z0-9._-]{1,63} без '..')", id)
	}
	return id, nil
}

func runRAGIngestPlugin(env *ctxRunEnv, args []string) error {
	if len(args) == 0 {
		return errors.New(ragIngestPluginUsage)
	}
	if agentcli.WantsHelp(args) {
		_, err := fmt.Fprintln(env.out, ragIngestPluginUsage)
		return err
	}
	var cli struct {
		PluginID string   `arg:""`
		Prefix   string   `name:"prefix"`
		MaxItems int      `name:"max-items"`
		Title    string   `name:"title"`
		JSON     bool     `name:"json"`
		Extra    []string `arg:"" optional:""`
	}
	valueFlags := map[string]bool{"prefix": true, "max-items": true, "title": true}
	boolFlags := map[string]bool{"json": true}
	if err := parseRAGKong("rag ingest-plugin", &cli, args, valueFlags, boolFlags); err != nil || len(cli.Extra) > 0 {
		return errors.New(ragIngestPluginUsage)
	}
	pluginID, err := validateRAGPluginID(cli.PluginID)
	if err != nil {
		return err
	}
	if cli.MaxItems < 0 {
		return errors.New("--max-items должен быть положительным числом")
	}
	if hasExplicitMaxItemsZero(args) {
		return errors.New("--max-items должен быть положительным числом")
	}
	title := strings.TrimSpace(cli.Title)
	if len(title) > 512 || strings.ContainsRune(title, 0) {
		return errors.New("некорректный --title")
	}
	prefix := strings.TrimSpace(cli.Prefix)
	if strings.ContainsRune(prefix, 0) {
		return errors.New("некорректный --prefix")
	}

	payload := map[string]any{
		"plugin_id": pluginID,
	}
	if prefix != "" {
		payload["prefix"] = prefix
	}
	if cli.MaxItems > 0 {
		payload["max_items"] = cli.MaxItems
	}
	if title != "" {
		payload["title"] = title
	}

	raw, err := callDeskOperatorRAG(env, http.MethodPost, "/api/rag/ingest/plugin", payload, 5*time.Minute)
	if err != nil {
		return err
	}
	if cli.JSON {
		return writePrettyJSON(env.out, raw)
	}
	var view ragPluginIngestView
	if json.Unmarshal(raw, &view) != nil || (view.Source == nil && view.Mode == "") {
		return writePrettyJSON(env.out, raw)
	}
	return writeRAGPluginIngestSummary(env.out, pluginID, view)
}

func hasExplicitMaxItemsZero(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := strings.TrimSpace(args[i])
		if a == "--" {
			return false
		}
		switch a {
		case "--max-items=0", "-max-items=0":
			return true
		case "--max-items", "-max-items":
			if i+1 < len(args) && strings.TrimSpace(args[i+1]) == "0" {
				return true
			}
		}
	}
	return false
}

func writeRAGPluginIngestSummary(out io.Writer, pluginID string, v ragPluginIngestView) error {
	mode := cmp.Or(strings.TrimSpace(v.Mode), "lexical_only")
	sourceKey := "plugin-" + pluginID
	title := pluginID
	trust := "untrusted"
	if v.Source != nil {
		sourceKey = cmp.Or(strings.TrimSpace(v.Source.SourceKey), sourceKey)
		title = cmp.Or(strings.TrimSpace(v.Source.Title), title)
		trust = cmp.Or(strings.TrimSpace(v.Source.Trust), trust)
	}
	if _, err := fmt.Fprintf(
		out,
		"Плагин %s синхронизирован в RAG: источник %s (%s, trust=%s, режим=%s) - %d док., %d чанк., %d вект., без изменений: %d\n",
		pluginID, sourceKey, title, trust, mode,
		v.IndexedDocs, v.IndexedChunks, v.EmbeddedChunks, v.SkippedUnchanged,
	); err != nil {
		return err
	}
	if embErr := strings.TrimSpace(v.EmbeddingError); embErr != "" {
		if _, err := fmt.Fprintf(out, "Предупреждение векторизации: %s\n", embErr); err != nil {
			return err
		}
	}
	return nil
}
