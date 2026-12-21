// Package artifacts validates, redacts, stores and serves review evidence.
package artifacts

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxImageBytes   = 2 << 20   // 2 MiB
	MaxTextBytes    = 256 << 10 // 256 KiB
	MaxRequestBytes = 4 << 20   // 4 MiB JSON envelope for base64 image uploads
	MaxPerScope     = 12
	MaxCaptionRunes = 300
	maxGroupRunes   = 100
)

var (
	treeSHARe = regexp.MustCompile(`^[0-9a-f]{40}$`)
	taskKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$`)
	partKeyRe = regexp.MustCompile(`^R[0-9]+$`)
)

type createRequest struct {
	RequestID     int64  `json:"request_id"`
	RunID         int64  `json:"run_id"`
	TaskKey       string `json:"task_key"`
	PartKey       string `json:"part_key"`
	TreeSHA       string `json:"tree_sha"`
	Kind          string `json:"kind"`
	Provenance    string `json:"provenance"`
	Caption       string `json:"caption"`
	GroupKey      string `json:"group_key"`
	Variant       string `json:"variant"`
	MediaType     string `json:"media_type"`
	ContentBase64 string `json:"content_base64"`
	ContentText   string `json:"content_text"`
}

// Input holds validated content before sensitive data is removed.
type Input struct {
	RequestID, RunID             int64
	TaskKey, PartKey, TreeSHA    string
	Kind, Provenance, Caption    string
	GroupKey, Variant, MediaType string
	Data                         []byte
	// ApplyMergeLimits is set only by Desk for internally captured merge logs.
	ApplyMergeLimits func(log, caption string) (string, string)
}

func isImage(mt string) bool {
	return mt == "image/png" || mt == "image/webp" || mt == "image/jpeg"
}

func isText(mt string) bool {
	return mt == "text/plain" || mt == "application/json"
}

func allowedMIME(mt string) bool {
	return isImage(mt) || isText(mt)
}

func normalizeMIME(raw string) string {
	mt, _, _ := strings.Cut(raw, ";")
	return strings.ToLower(strings.TrimSpace(mt))
}

func validatePayload(req createRequest) (Input, error) {
	if req.RequestID < 0 || req.RunID < 0 {
		return Input{}, errors.New("request_id и run_id должны быть неотрицательными")
	}
	taskKey, partKey := strings.ToUpper(strings.TrimSpace(req.TaskKey)), strings.ToUpper(strings.TrimSpace(req.PartKey))
	if taskKey != "" && !taskKeyRe.MatchString(taskKey) {
		return Input{}, fmt.Errorf("некорректный task_key %q", req.TaskKey)
	}
	if partKey != "" && !partKeyRe.MatchString(partKey) {
		return Input{}, fmt.Errorf("некорректный part_key %q", req.PartKey)
	}
	if req.RequestID == 0 && req.RunID == 0 && (taskKey == "" || partKey == "") {
		return Input{}, errors.New("укажите request_id, run_id или пару task_key + part_key")
	}
	treeSHA := strings.ToLower(strings.TrimSpace(req.TreeSHA))
	if !treeSHARe.MatchString(treeSHA) {
		return Input{}, errors.New("tree_sha должен быть 40-символьным hex SHA")
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	switch kind {
	case "screenshot", "command_log", "http_trace", "terminal_capture":
	default:
		return Input{}, fmt.Errorf("недопустимый kind %q", req.Kind)
	}
	provenance := strings.ToLower(strings.TrimSpace(req.Provenance))
	if provenance == "" {
		provenance = "agent_uploaded"
	}
	if provenance != "harness_captured" && provenance != "agent_uploaded" {
		return Input{}, fmt.Errorf("недопустимый provenance %q", req.Provenance)
	}
	variant := strings.ToLower(strings.TrimSpace(req.Variant))
	switch variant {
	case "", "before", "after", "desktop", "mobile":
	default:
		return Input{}, fmt.Errorf("недопустимый variant %q", req.Variant)
	}
	mediaType := normalizeMIME(req.MediaType)
	if !allowedMIME(mediaType) {
		return Input{}, fmt.Errorf("недопустимый media_type %q", req.MediaType)
	}
	if (kind == "screenshot") != isImage(mediaType) {
		return Input{}, errors.New("несоответствие kind и media_type")
	}
	caption, groupKey := strings.TrimSpace(req.Caption), strings.TrimSpace(req.GroupKey)
	if strings.ContainsAny(caption, "\r\n\x00") || utf8.RuneCountInString(caption) > MaxCaptionRunes {
		return Input{}, errors.New("caption должен быть однострочным до 300 символов")
	}
	if strings.ContainsAny(groupKey, "\r\n\x00") || utf8.RuneCountInString(groupKey) > maxGroupRunes {
		return Input{}, errors.New("group_key должен быть однострочным до 100 символов")
	}
	rawData, err := decodeContent(mediaType, req.ContentBase64, req.ContentText)
	if err != nil {
		return Input{}, err
	}
	if err := verifyMagicBytes(mediaType, rawData); err != nil {
		return Input{}, err
	}
	return Input{
		RequestID: req.RequestID, RunID: req.RunID, TaskKey: taskKey, PartKey: partKey,
		TreeSHA: treeSHA, Kind: kind, Provenance: provenance, Caption: caption,
		GroupKey: groupKey, Variant: variant, MediaType: mediaType, Data: rawData,
	}, nil
}

func decodeContent(mediaType, contentBase64, contentText string) ([]byte, error) {
	hasB64, hasText := strings.TrimSpace(contentBase64) != "", contentText != ""
	if hasB64 == hasText {
		return nil, errors.New("передайте ровно одно поле: content_base64 или content_text")
	}
	var data []byte
	if hasB64 {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(contentBase64))
		if err != nil {
			return nil, errors.New("некорректная кодировка content_base64")
		}
		data = decoded
	} else {
		if !isText(mediaType) {
			return nil, errors.New("content_text допускается только для text/plain и application/json")
		}
		data = []byte(contentText)
	}
	if len(data) == 0 {
		return nil, errors.New("содержимое артефакта не может быть пустым")
	}
	maxBytes := MaxTextBytes
	if isImage(mediaType) {
		maxBytes = maxImageBytes
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("размер артефакта %d байт превышает лимит %d байт для %s", len(data), maxBytes, mediaType)
	}
	return data, nil
}

func verifyMagicBytes(mediaType string, data []byte) error {
	switch mediaType {
	case "image/png":
		if len(data) < 8 || !bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) || http.DetectContentType(data) != "image/png" {
			return errors.New("содержимое не соответствует сигнатуре PNG (image/png)")
		}
	case "image/jpeg":
		if len(data) < 3 || data[0] != 0xff || data[1] != 0xd8 || data[2] != 0xff || http.DetectContentType(data) != "image/jpeg" {
			return errors.New("содержимое не соответствует сигнатуре JPEG (image/jpeg)")
		}
	case "image/webp":
		if len(data) < 12 || !bytes.Equal(data[:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) || http.DetectContentType(data) != "image/webp" {
			return errors.New("содержимое не соответствует сигнатуре WebP (image/webp)")
		}
	case "text/plain":
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			return errors.New("text/plain должен быть валидным UTF-8 без NUL-байтов")
		}
	case "application/json":
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) || !json.Valid(data) {
			return errors.New("application/json должен быть валидным UTF-8 JSON")
		}
	default:
		return fmt.Errorf("недопустимый media_type %q", mediaType)
	}
	return nil
}
