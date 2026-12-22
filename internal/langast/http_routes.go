package langast

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type HTTPSource struct {
	File       string   `json:"file"`
	Line       int      `json:"line,omitempty"`
	Symbol     string   `json:"symbol,omitempty"`
	Response   string   `json:"response,omitempty"`
	Components []string `json:"components,omitempty"`
}
type HTTPCall struct {
	Method  string      `json:"method"`
	Path    string      `json:"path"`
	Server  bool        `json:"server"`
	Source  HTTPSource  `json:"source"`
	Handler *HTTPSource `json:"handler,omitempty"`
}

func HTTPMethod(m string) bool {
	switch m {
	case "GET", "HEAD", "PUT", "PATCH", "POST", "DELETE", "OPTIONS", "TRACE", "CONNECT":
		return true
	}
	return false
}

func HTTPCalls(ctx context.Context, dir string) ([]HTTPCall, Coverage, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, Coverage{}, err
	}
	defer root.Close()
	var calls []HTTPCall
	cov := Coverage{SkippedFiles: map[string]int{}}
	err = fs.WalkDir(root.FS(), ".", func(file string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			cov.WalkIncomplete = true
			cov.WalkErrors++
			return nil
		}
		if d.IsDir() {
			if file != "." && isInventoryExcludedDir(file) {
				cov.ExcludedDirs++
				return fs.SkipDir
			}
			return nil
		}
		if !isImpactTS(DetectByPath(file)) && DetectByPath(file) != LangGo {
			return nil
		}
		if !d.Type().IsRegular() {
			cov.SkippedFiles["non_regular"]++
			return nil
		}
		if isGeneratedPath(file) || isTSDeclaration(file) {
			cov.ExcludedGenerated++
			return nil
		}
		info, err := d.Info()
		if err != nil {
			cov.SkippedFiles["read_error"]++
			return nil
		}
		if info.Size() > maxSourceBytes {
			cov.SkippedFiles["too_large"]++
			return nil
		}
		src, err := root.ReadFile(file)
		if err != nil {
			cov.SkippedFiles["read_error"]++
			return nil
		}
		if hasGeneratedHeader(src) {
			cov.ExcludedGenerated++
			return nil
		}
		parse := readHTTPCalls
		if DetectByPath(file) == LangGo {
			parse = goHTTPCalls
		}
		found, partial, err := parse(file, src)
		if err != nil {
			cov.SkippedFiles["parse_error"]++
			return nil
		}
		cov.IndexedFiles++
		if partial {
			cov.PartialParses++
		}
		calls = append(calls, found...)
		return nil
	})
	return calls, cov, err
}

// ExtractHTTPCalls extracts server route registrations and HTTP client calls from one Go or TS/JS source file.
func ExtractHTTPCalls(file string, src []byte) ([]HTTPCall, bool, error) {
	lang := DetectByPath(file)
	if lang == LangGo {
		return goHTTPCalls(file, src)
	}
	if isImpactTS(lang) {
		return readHTTPCalls(file, src)
	}
	return nil, false, nil
}

func HTTPTestFile(file string) bool {
	if IsTestPath(file) {
		return true
	}
	dirs := strings.Split(path.Dir(file), "/")
	return slices.Contains(dirs, "test") || slices.Contains(dirs, "tests") || slices.Contains(dirs, "__tests__")
}

var httpParam = regexp.MustCompile("^(:[a-zA-Z_][a-zA-Z0-9_]*|[{][a-zA-Z_][a-zA-Z0-9_]*[}])$")

// HTTPPattern preserves literal segments and normalizes whole path parameters.
func HTTPPattern(url string) string {
	segments := strings.Split(url, "/")
	for i, s := range segments {
		if httpParam.MatchString(s) {
			segments[i] = ":"
		}
	}
	return strings.Join(segments, "/")
}

// HTTPMatch returns the literal specificity of a route, or -1 on a mismatch.
func HTTPMatch(pattern, url string) int {
	a, b := strings.Split(HTTPPattern(pattern), "/"), strings.Split(HTTPPattern(url), "/")
	if len(a) != len(b) {
		return -1
	}
	score := 0
	for i, s := range a {
		if s == ":" && b[i] != "" {
			continue
		}
		if s != b[i] {
			return -1
		}
		score++
	}
	return score
}

var goHTTPCallHints = [][]byte{
	[]byte("Handle"),
	[]byte("huma."),
	[]byte(".Get("),
	[]byte(".Post("),
	[]byte(".Put("),
	[]byte(".Delete("),
	[]byte(".Patch("),
	[]byte(".Head("),
	[]byte(".Options("),
}

func hasGoHTTPCallHint(src []byte) bool {
	for _, hint := range goHTTPCallHints {
		if bytes.Contains(src, hint) {
			return true
		}
	}
	return false
}

func goChiMethod(name string) string {
	switch name {
	case "Get", "Post", "Put", "Delete", "Patch", "Head", "Options":
		return strings.ToUpper(name)
	default:
		return ""
	}
}

func goStringLiteral(n ast.Expr, consts map[string]string) (string, bool) {
	switch v := n.(type) {
	case *ast.BasicLit:
		if v.Kind == token.STRING {
			raw, err := strconv.Unquote(v.Value)
			return raw, err == nil
		}
	case *ast.Ident:
		raw, ok := consts[v.Name]
		return raw, ok
	case *ast.BinaryExpr:
		if v.Op == token.ADD {
			left, lok := goStringLiteral(v.X, consts)
			right, rok := goStringLiteral(v.Y, consts)
			if lok && rok {
				return left + right, true
			}
		}
	case *ast.ParenExpr:
		return goStringLiteral(v.X, consts)
	case *ast.SelectorExpr:
		if pkg, ok := v.X.(*ast.Ident); ok && pkg.Name == "http" {
			if name, ok := strings.CutPrefix(v.Sel.Name, "Method"); ok && HTTPMethod(strings.ToUpper(name)) {
				return strings.ToUpper(name), true
			}
		}
	}
	return "", false
}

func collectGoStringConsts(root *ast.File) map[string]string {
	consts := map[string]string{}
	for _, decl := range root.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					break
				}
				if val, ok := goStringLiteral(vs.Values[i], consts); ok {
					consts[name.Name] = val
				}
			}
		}
	}
	return consts
}

func goHTTPCalls(file string, src []byte) ([]HTTPCall, bool, error) {
	if !hasGoHTTPCallHint(src) {
		return nil, false, nil
	}
	set := token.NewFileSet()
	root, err := parser.ParseFile(set, file, src, parser.SkipObjectResolution)
	if root == nil {
		return nil, false, err
	}
	consts := collectGoStringConsts(root)
	var calls []HTTPCall
	symbol := func(n ast.Expr) string {
		if _, ok := n.(*ast.FuncLit); ok {
			return "inline"
		}
		return string(src[set.Position(n.Pos()).Offset:set.Position(n.End()).Offset])
	}
	literal := func(n ast.Expr) string {
		raw, _ := goStringLiteral(n, consts)
		return raw
	}
	ast.Inspect(root, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		fn, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		c := HTTPCall{Server: true, Source: HTTPSource{File: file, Line: set.Position(n.Pos()).Line, Symbol: symbol(fn)}}
		switch {
		case (fn.Sel.Name == "HandleFunc" || fn.Sel.Name == "Handle") && (symbol(fn.X) == "mux" || symbol(fn.X) == "http"):
			pattern := literal(call.Args[0])
			c.Method, c.Path, _ = strings.Cut(pattern, " ")
		case symbol(fn) == "huma.Register" && len(call.Args) == 3:
			op, ok := call.Args[1].(*ast.CompositeLit)
			if !ok {
				return true
			}
			for _, el := range op.Elts {
				pair, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				switch symbol(pair.Key) {
				case "Path":
					c.Path = literal(pair.Value)
				case "Method":
					c.Method = literal(pair.Value)
					if name, ok := strings.CutPrefix(symbol(pair.Value), "http.Method"); ok {
						c.Method = strings.ToUpper(name)
					}
				}
			}
		case len(call.Args) == 2 && goChiMethod(fn.Sel.Name) != "":
			p := literal(call.Args[0])
			if !strings.HasPrefix(p, "/") {
				return true
			}
			c.Method = goChiMethod(fn.Sel.Name)
			c.Path = p
		default:
			return true
		}
		handler := call.Args[len(call.Args)-1]
		c.Handler = &HTTPSource{File: file, Line: set.Position(handler.Pos()).Line, Symbol: symbol(handler)}
		if lit, ok := handler.(*ast.FuncLit); ok && lit.Type.Results != nil && len(lit.Type.Results.List) > 0 {
			c.Handler.Response = symbol(lit.Type.Results.List[0].Type)
		}
		calls = append(calls, c)
		return true
	})
	return calls, err != nil, nil
}
