package reflexion

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	routeDollarBraceRe  = regexp.MustCompile(`\$\{[^}]+\}`)
	routeBraceRe        = regexp.MustCompile(`\{[^}]+\}`)
	routeColonParamRe   = regexp.MustCompile(`/:[A-Za-z_][A-Za-z0-9_]*`)
	routeSprintfParamRe = regexp.MustCompile(`/%[sdvxq]`)
)

func normalizeRouteTemplate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n\"'`;()") {
		return ""
	}
	switch {
	case strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://"):
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		s = u.Path
	case strings.HasPrefix(s, "${"):
		if end := strings.IndexByte(s, '}'); end >= 0 {
			s = s[end+1:]
		}
	case strings.HasPrefix(s, "%s/"):
		s = s[2:]
	case strings.HasPrefix(s, "%v/"):
		s = s[2:]
	}
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	s = routeDollarBraceRe.ReplaceAllString(s, "*")
	s = routeBraceRe.ReplaceAllString(s, "*")
	s = routeColonParamRe.ReplaceAllString(s, "/*")
	s = routeSprintfParamRe.ReplaceAllString(s, "/*")
	s = strings.TrimRight(s, "/")
	if s == "/mcp" || strings.HasPrefix(s, "/mcp/") {
		return s
	}
	if strings.HasPrefix(s, "/api/") && len(s) > len("/api/") {
		return s
	}
	if strings.HasPrefix(s, "/files/") && len(s) > len("/files/") {
		return s
	}
	return ""
}
