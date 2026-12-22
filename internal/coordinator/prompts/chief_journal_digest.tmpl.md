Generate a concise {{.Label}} for the Chief Coordinator Journal for {{.EntryDate}} strictly grounded in the PostgreSQL facts below.
Rules:
- Use ONLY facts and identifiers from the JSON below (never invent tasks, commits, cards, or counts).
- NEVER emit LLM confidence percentages or include private data or secrets.
- {{.LanguageRule}}
- Return a single ```vrn-journal JSON block: {"title":"...","body_markdown":"...","refs":["VRN-..."]}.

PG17 facts:
```json
{{.FactsJSON}}
```
