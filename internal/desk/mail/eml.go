// Package mail reads private EML messages and prepares audited text for Desk storage.
package mail

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"os"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"vernier/internal/security"
)

const maxEML = 8 << 20
const MaxText = 256 << 10

var errEML = errors.New("не удалось прочитать письмо")
var mailID = regexp.MustCompile("<[^<>@[:space:][:cntrl:]]+@[^<>@[:space:][:cntrl:]]+>")

type Message struct {
	ExternalID          string
	Parents             []string
	Title, Sender, Body string
	Private             bool
	RawSHA256           string
	SanitizedBlob       []byte
	AuditFindings       []security.AuditFinding
}

func readEML(root *os.Root, name string) (Message, error) {
	var msg Message
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return msg, errEML
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxEML {
		return msg, errEML
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxEML+1))
	if err != nil || int64(len(raw)) != info.Size() {
		return msg, errEML
	}
	return ParseEML(raw)
}

func ParseEML(raw []byte) (Message, error) {
	var msg Message
	sum := sha256.Sum256(raw)
	msg.RawSHA256 = hex.EncodeToString(sum[:])
	header := raw[:min(len(raw), 128<<10)]
	if !bytes.Contains(header, []byte("\r\n\r\n")) && !bytes.Contains(header, []byte("\n\n")) {
		return msg, errEML
	}
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return msg, errEML
	}
	hdr := textproto.MIMEHeader(m.Header)
	id := strings.TrimSpace(hdr.Get("Message-ID"))
	if len(hdr.Values("Message-ID")) != 1 || len(id) > 998 || id == "" || mailID.FindString(id) != id || !utf8.ValidString(id) {
		return msg, errEML
	}
	msg.ExternalID = strings.Clone(id)
	for _, field := range []string{"In-Reply-To", "References"} {
		refs := mailID.FindAllString(strings.Join(hdr.Values(field), " "), 257)
		if len(refs) > 256 {
			return msg, errEML
		}
		for i := len(refs) - 1; i >= 0; i-- {
			if refs[i] == id || len(refs[i]) > 998 || !utf8.ValidString(refs[i]) {
				return msg, errEML
			}
			msg.Parents = append(msg.Parents, strings.Clone(refs[i]))
		}
	}
	sender, err := mail.ParseAddress(hdr.Get("From"))
	if err != nil {
		return msg, errEML
	}
	from := sender.Address
	if sender.Name != "" {
		from = sender.Name + " <" + sender.Address + ">"
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(hdr.Get("Subject"))
	if err != nil || !safeHeader(from) || !safeHeader(subject) {
		return msg, errEML
	}
	subject = NormalizeTitle(subject)
	body, err := plainPart(hdr, m.Body, 0)
	if err != nil || body == "" {
		return msg, errEML
	}
	msg.Title, msg.Sender, msg.Body = strings.Clone(subject), strings.Clone(from), body
	msg.Private = true
	return msg, nil
}

func safeHeader(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
}

// Only inline plain text enters the local context.
func plainPart(h textproto.MIMEHeader, src io.Reader, depth int) (string, error) {
	if depth > 8 {
		return "", errEML
	}
	if d := h.Get("Content-Disposition"); d != "" {
		disposition, params, err := mime.ParseMediaType(d)
		if err != nil || disposition != "inline" || params["filename"] != "" {
			return "", nil
		}
	}
	kind := "text/plain"
	var params map[string]string
	if media := h.Get("Content-Type"); media != "" {
		var err error
		kind, params, err = mime.ParseMediaType(media)
		if err != nil {
			return "", errEML
		}
		if params["name"] != "" {
			return "", nil
		}
	}
	if strings.HasPrefix(kind, "multipart/") {
		reader := multipart.NewReader(src, params["boundary"])
		var chosen string
		for {
			p, err := reader.NextRawPart()
			if err == io.EOF {
				return chosen, nil
			}
			if err != nil {
				return "", errEML
			}
			if chosen == "" {
				chosen, err = plainPart(p.Header, p, depth+1)
				if err != nil {
					return "", errEML
				}
			}
			p.Close()
		}
	}
	if kind != "text/plain" {
		return "", nil
	}
	switch strings.ToLower(params["charset"]) {
	case "", "utf-8", "utf8", "us-ascii", "ascii":
	default:
		return "", nil
	}
	switch strings.ToLower(h.Get("Content-Transfer-Encoding")) {
	case "base64":
		src = base64.NewDecoder(base64.StdEncoding, src)
	case "quoted-printable":
		src = quotedprintable.NewReader(src)
	case "", "7bit", "8bit", "binary":
	default:
		return "", errEML
	}
	b, err := io.ReadAll(io.LimitReader(src, MaxText+1))
	if err != nil || len(b) > MaxText || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", errEML
	}
	return strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n")), nil
}
