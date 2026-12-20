package contextpack

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"vernier/internal/agentcli/deskclient"
)

const (
	vernierResourcePrefix = "vernier://resources/"
	vikingResourcePrefix  = "viking://resources/"
)

// NormalizeResourceURI canonicalizes legacy viking://resources/ URIs to vernier://resources/.
func NormalizeResourceURI(uri string) string {
	if rest, ok := strings.CutPrefix(uri, vikingResourcePrefix); ok {
		return vernierResourcePrefix + rest
	}
	return uri
}

func cutResourcePrefix(uri string) (string, bool) {
	if rest, ok := strings.CutPrefix(uri, vernierResourcePrefix); ok {
		return rest, true
	}
	return strings.CutPrefix(uri, vikingResourcePrefix)
}

func IsVikingSearchArgs(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "-overview" || arg == "--overview" || arg == "-read" || arg == "--read" ||
			strings.HasPrefix(arg, "-overview=") || strings.HasPrefix(arg, "--overview=") ||
			strings.HasPrefix(arg, "-read=") || strings.HasPrefix(arg, "--read=") {
			return true
		}
	}
	return false
}

func parseVikingSearchArgs(args []string) (mode, uri string, err error) {
	const needURI = "укажите URI ресурса vernier://resources/... (или legacy viking://resources/...)"
	set := func(nextMode, val string) error {
		if mode != "" {
			return errors.New("укажите ровно один режим чтения: -overview или -read")
		}
		if strings.TrimSpace(val) == "" {
			return errors.New(needURI)
		}
		mode, uri = nextMode, val
		return nil
	}
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") {
			return "", "", fmt.Errorf("%s", deskclient.UsageText)
		}
		name, val, hasEq := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(args[i], "--"), "-"), "=")
		if name != "overview" && name != "read" {
			return "", "", fmt.Errorf("%s", deskclient.UsageText)
		}
		if !hasEq {
			if i+1 >= len(args) {
				return "", "", errors.New(needURI)
			}
			i++
			val = args[i]
		}
		if err := set(name, val); err != nil {
			return "", "", err
		}
	}
	if mode == "" || uri == "" {
		return "", "", errors.New(needURI)
	}
	return mode, uri, nil
}

func validateVikingResourceURI(uri, scope string) error {
	if err := checkVikingRawURI(uri); err != nil {
		return err
	}
	normURI := NormalizeResourceURI(uri)
	var normScope string
	if scope != "" {
		decodedScope, err := decodeVikingURI(scope, "")
		if err != nil {
			return err
		}
		normScope = strings.TrimRight(NormalizeResourceURI(decodedScope), "/") + "/"
		if !strings.HasPrefix(normURI, normScope) {
			return errors.New("некорректный URI ресурса vernier://resources/: выход за пределы области scope")
		}
	}
	_, err := decodeVikingURI(normURI, normScope)
	return err
}

func decodeVikingURI(uri, normScope string) (string, error) {
	if err := checkVikingRawURI(uri); err != nil {
		return "", err
	}
	cur := NormalizeResourceURI(uri)
	for range 2 {
		next, err := url.PathUnescape(cur)
		if err != nil {
			return "", errors.New("некорректный URI ресурса vernier://resources/: некорректное percent-кодирование")
		}
		if next == cur {
			break
		}
		if err := checkVikingRawURI(next); err != nil {
			return "", err
		}
		next = NormalizeResourceURI(next)
		if normScope != "" && !strings.HasPrefix(next, normScope) {
			return "", errors.New("некорректный URI ресурса vernier://resources/: выход за пределы области scope")
		}
		cur = next
	}
	if strings.Contains(cur, "%") {
		if extra, err := url.PathUnescape(cur); err != nil || extra != cur {
			return "", errors.New("некорректный URI ресурса vernier://resources/: избыточное percent-кодирование")
		}
	}
	return cur, nil
}

func checkVikingRawURI(uri string) error {
	rest, ok := cutResourcePrefix(uri)
	if !ok {
		return errors.New("некорректный URI ресурса vernier://resources/: требуется префикс vernier://resources/ или viking://resources/")
	}
	for i := 0; i < len(uri); i++ {
		if uri[i] < 0x20 || uri[i] == 0x7f {
			return errors.New("некорректный URI ресурса vernier://resources/: запрещённые управляющие символы")
		}
	}
	if strings.ContainsAny(uri, "?#\\") {
		return errors.New("некорректный URI ресурса vernier://resources/: запрещённые символы в URI")
	}
	lower := strings.ToLower(uri)
	for _, forbidden := range []string{"%2e", "%2f", "%5c", "%00", "%0a", "%0d"} {
		if strings.Contains(lower, forbidden) {
			return errors.New("некорректный URI ресурса vernier://resources/: запрещённая percent-последовательность")
		}
	}
	if rest == "" || strings.HasPrefix(rest, "/") || strings.Contains(rest, "//") {
		return errors.New("некорректный URI ресурса vernier://resources/: пустой путь или двойной слэш")
	}
	trimmed := strings.TrimSuffix(rest, "/")
	if trimmed == "" {
		return errors.New("некорректный URI ресурса vernier://resources/: отсутствует сегмент ресурса")
	}
	for _, part := range strings.Split(trimmed, "/") {
		if part == "" || part == "." || part == ".." {
			return errors.New("некорректный URI ресурса vernier://resources/: обнаружен path traversal сегмент")
		}
	}
	return nil
}

var VikingBrowseModes = []string{"abstract", "overview", "read", "ls", "tree", "relations"}

type VikingBrowseEntry struct {
	URI   string `json:"uri"`
	Name  string `json:"name,omitempty"`
	IsDir bool   `json:"is_dir,omitempty"`
}

func parseVikingBrowseArgs(args []string) (string, string, error) {
	const needURI = "укажите режим навигации и URI ресурса vernier://resources/... (или legacy viking://resources/...)"
	if len(args) > 0 && args[0] == "browse" {
		args = args[1:]
	}
	if len(args) == 0 || len(args) > 2 {
		return "", "", errors.New(needURI)
	}
	raw, val, hasEq := strings.Cut(args[0], "=")
	mode := strings.TrimPrefix(strings.TrimPrefix(raw, "--"), "-")
	if !slices.Contains(VikingBrowseModes, mode) || (hasEq && !strings.HasPrefix(args[0], "-")) {
		return "", "", fmt.Errorf("%s", deskclient.UsageText)
	}
	if !hasEq && len(args) == 2 {
		val = args[1]
	}
	if (hasEq && len(args) != 1) || (!hasEq && len(args) != 2) || strings.TrimSpace(val) == "" {
		return "", "", errors.New(needURI)
	}
	return mode, val, nil
}

func VikingBrowseCommand(args []string) (object, error) {
	mode, uri, err := parseVikingBrowseArgs(args)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	if mode == "overview" || mode == "read" {
		return VikingResourceCommand(ctx, []string{"-" + mode, uri})
	}
	if err := validateVikingResourceURI(uri, ""); err != nil {
		return nil, err
	}
	if mode == "relations" {
		return nil, errors.New("внешний OpenViking удалён (ADR-0026): режим relations не поддерживается; используйте локальные режимы abstract/overview/read/ls/tree или vrn agent rag")
	}
	if res, handled, lerr := localVikingResource(ctx, mode, uri); handled {
		return res, lerr
	}
	return nil, errors.New("поддерживается только локальная навигация по ресурсам текущего репозитория vernier://resources/git/local-.../")
}

func VikingResourceCommand(ctx context.Context, args []string) (object, error) {
	mode, uri, err := parseVikingSearchArgs(args)
	if err != nil {
		return nil, err
	}
	if err := validateVikingResourceURI(uri, ""); err != nil {
		return nil, err
	}
	if mode == "read" && strings.HasSuffix(uri, "/") {
		return nil, errors.New("некорректный URI ресурса vernier://resources/: для чтения L2 требуется URI файла")
	}
	if res, handled, lerr := localVikingResource(ctx, mode, uri); handled {
		return res, lerr
	}
	return nil, errors.New("поддерживается только локальное чтение ресурсов текущего репозитория vernier://resources/git/local-.../")
}
