package main

type contextSearchReply struct {
	code int
	body string
}

type contextSearchScenario struct {
	name       string
	query      string
	reply      contextSearchReply
	wantCalls  bool
	wantStatus string
	wantMode   string
	wantAvail  bool
	wantSubstr string
}

func contextSearchScenarios() []contextSearchScenario {
	return []contextSearchScenario{
		{
			name:  "semantic_with_git_refs",
			query: "inbox recovery",
			reply: contextSearchReply{
				code: 200,
				body: `{"available":true,"status":"ok","scope":"viking://resources/git/demo/","backend":"ctx_hub","mode":"semantic","reason":"Найдены совпадения.","hits":[
					{"URI":"viking://resources/git/demo/docs/adr/ADR-0004-inbox-recovery.md","Title":"ADR-0004","Abstract":"Восстановление inbox","Score":0.9},
					{"URI":"viking://resources/git/demo/docs/adr/ADR-9999-missing.md","Title":"Missing","Abstract":"Нет","Score":0.3}
				],"git_ref":{"branch":"main","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","status":"verified","refs":[
					{"uri":"viking://resources/git/demo/docs/adr/ADR-0004-inbox-recovery.md","path":"docs/adr/ADR-0004-inbox-recovery.md","adr":"ADR-0004","branch":"main","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","status":"verified","verified":true},
					{"uri":"viking://resources/git/demo/docs/adr/ADR-9999-missing.md","path":"docs/adr/ADR-9999-missing.md","branch":"main","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","status":"unverified","verified":false,"reason":"файл не найден в целевой ветке Git"}
				]}}`,
			},
			wantCalls:  true,
			wantStatus: "ok",
			wantMode:   "semantic",
			wantAvail:  true,
			wantSubstr: "ADR-0004",
		},
		{
			name:  "text_fallback",
			query: "contract",
			reply: contextSearchReply{
				code: 200,
				body: `{"available":true,"status":"ok","scope":"viking://resources/git/demo/","backend":"ctx_hub","mode":"text_fallback","limitation":"CTX Hub выполнил резервный текстовый поиск.","hits":[{"URI":"viking://resources/git/demo/a.md","Title":"A"}]}`,
			},
			wantCalls:  true,
			wantStatus: "ok",
			wantMode:   "text_fallback",
			wantAvail:  true,
			wantSubstr: "резервный текстовый",
		},
		{
			name:  "undisclosed_from_hub",
			query: "contract",
			reply: contextSearchReply{
				code: 200,
				body: `{"available":true,"status":"ok","scope":"viking://resources/git/demo/","backend":"ctx_hub","mode":"undisclosed","limitation":"CTX Hub не раскрыл способ поиска в ответе.","hits":[{"URI":"viking://resources/git/demo/a.md","Title":"A"}]}`,
			},
			wantCalls:  true,
			wantStatus: "ok",
			wantMode:   "undisclosed",
			wantAvail:  true,
			wantSubstr: "не раскрыл способ поиска",
		},
		{
			name:  "no_matches",
			query: "absent",
			reply: contextSearchReply{
				code: 200,
				body: `{"available":true,"status":"no_matches","scope":"viking://resources/git/demo/","backend":"openviking","mode":"semantic","reason":"Совпадений нет.","hits":[]}`,
			},
			wantCalls:  true,
			wantStatus: "no_matches",
			wantMode:   "semantic",
			wantAvail:  true,
		},
		{
			name:  "unconfigured",
			query: "contract",
			reply: contextSearchReply{
				code: 501,
				body: `{"available":false,"status":"unconfigured","reason":"Поиск не настроен.","limitation":"Настройте OpenViking или CTX Hub.","hits":[]}`,
			},
			wantCalls:  true,
			wantStatus: "unconfigured",
			wantAvail:  false,
			wantSubstr: "Поиск не настроен",
		},
		{
			name:  "index_unavailable",
			query: "contract",
			reply: contextSearchReply{
				code: 503,
				body: `{"available":false,"status":"index_unavailable","scope":"viking://resources/git/demo/","backend":"openviking","reason":"Индекс недоступен.","hits":[]}`,
			},
			wantCalls:  true,
			wantStatus: "index_unavailable",
			wantAvail:  false,
		},
		{
			name:       "bad_query_whitespace",
			query:      "   ",
			wantCalls:  false,
			wantStatus: "bad_query",
			wantAvail:  false,
		},
	}
}
