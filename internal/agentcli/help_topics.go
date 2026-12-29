package agentcli

const usage = `vrn agent [-port 8791] COMMAND
vrn-agent [-port 8791] COMMAND
  inbox [-consumer NAME] [-project NAME] [-task VRN-N [-run ID]] [-summary | -page-size N | -page TOKEN]
  watch [-consumer NAME] [-project NAME] [-task VRN-N [-run ID]] [-timeout 2m]
  ack [-consumer NAME] [-project NAME] [-task VRN-N [-run ID]] -cursor TOKEN
  review REQUEST
  brief [-holder AGENT] [-ready] [-compact]
  doctor [-brownfield] [-garden]
  worktree audit [-stale-after 1h] [-branch NAME]
  spec list [-full] | spec show NAME | spec validate [CHANGE] | spec archive SLUG [--dry-run] [--dir DIR] | spec (abstract|overview|read|ls|tree|browse) VERNIER_URI
  adr list | adr show ADR-NNNN
  arch trace [-full] [CAPABILITY|COMPONENT|ADR-NNNN|FILE]
  arch check [-reflexion] [-strict] [-erosion] [-base REF] [-max-func-lines N] [-max-file-lines N] [-max-nesting N] [-max-cognitive-complexity N] [-max-clone-ratio F] [-dir DIR]
  arch bootstrap [-dir DIR] [--write] [--force]
  code (map [DIR] [-budget 8192] | outline PATH | refs SYMBOL [DIR] | impact PATH_OR_SYMBOL... | http [-snapshot FILE] [-base REF]) [-dir ROOT]
  context [VRN-N] [--part R<N>] [--tier auto|l0|l1|l2] [--with-cursor] [--since CURSOR] [--search QUERY]
  next [-compact] VRN-N
  show [-compact] VRN-N
  thread LETTER
  search QUERY | search (-overview | -read) VERNIER_URI
  proposal -rev N -title TEXT -body TEXT [-row TEXT [-path PATH ...] [-check SCENARIO ...] ...]
  discover [-rev N] -title TEXT -body TEXT [-task VRN-N] [-part R1] [-run ID] [-holder AGENT] [-path PATH ...]
  ask VRN-N -rev N [-part R1] -title TEXT -body TEXT -option A -option B [-affects VRN-M[=OPTION][:REASON] ...]
  critical VRN-N -rev N -part R2 -change TEXT -body CONSEQUENCES
  progress VRN-N -rev N -body TEXT [-part R1 | -reply LETTER]
  plan VRN-N -rev N -row TEXT [-source ID] [-path PATH ...] [-depends REF ...] [-input VRN-M:R1 ...] [-check SCENARIO ...] [-row TEXT ...] [-spec FILE.md | -change SLUG [-draft DIR]] [-pdf NAME.pdf ...] [-impact R1 ...] [-replace]
  check VRN-N -rev N -check ID (-pass | -fail) [-body TEXT] [-digest SHA256]
  start VRN-N -rev N -part R1 [-holder AGENT]
  check-write VRN-N -run ID -part R1 (-all | -path PATH [-path PATH ...])
  test-guard [-base SHA] [-head SHA | -worktree] [-dir PATH]
  evaluate [-ref HEAD] [-dir DIR] [-timeout 5m] [-compare-base [-base REF]] [-mutate [-mutate-base REF] [-mutate-max 16] [-mutate-min-score 0]] [-scenario NAME ...] -cmd CMD [-cmd ...]
  stop VRN-N -rev N -run ID [-holder AGENT]
  submit VRN-N -rev N -part R1 -body TEXT [-run ID] [-sha SHA] [-holder AGENT] [-evidence FILE.json|-] [-no-push] [-issue KEY -jira-body TEXT]
  metrics [-window 7d]
  artifact attach -kind KIND -file PATH [-run ID | -request ID | -task VRN-N -part R1] [-caption TEXT] [-group KEY] [-variant VARIANT]
  discovery (draft | check FILE | promote FILE -id ID -rev N)
  audit [-dir DIR] [-warn-only] [PATH ...]
  consult VRN-N [-part R1] [-to AGENT] [-rev N -body TEXT [-reply LETTER] [-holder AGENT]]
  handoff show VRN-N -run ID -part R1 -to AGENT [-holder AGENT]
  handoff offer VRN-N -rev N -run ID -part R1 -to AGENT [-holder AGENT] [-body TEXT]
  handoff watch -handoff ID [-timeout 2m]
  handoff accept VRN-N -rev N -handoff ID -holder AGENT -accept [-body TEXT]
  handoff decline VRN-N -rev N -handoff ID -holder AGENT [-body TEXT]
  handoff cancel VRN-N -rev N -handoff ID -holder AGENT [-body TEXT]
  wait (-letter N | -request N | --reply-to N) [-timeout 2m]
  wave (spawn -parent-run ID (-workers JSON | -workers-file PATH) | status -wave ID)
  attention (list [-task VRN-N] [-run ID] | resolve -id ID -run RUN -outcome OUTCOME)
  uri (parse | format | validate | normalize) URI
  journal (list [-pinned] [-kind KIND] [-date YYYY-MM-DD] | show ID | search QUERY)
  rag (sources | search [-source KEY] [-authority 1..4] [-limit 8] QUERY | read [-toc] [-section TITLE] [-max-bytes 12000] RAG_URI)
  research (search [-sources arxiv,openalex] [-limit N] [-offline] QUERY | fetch ID)
  friction (-category CAT [-severity low|med|high] [-summary TEXT] [-suggestion TEXT] | list)
  merge-checks list [-repo KEY]
  merge-sync [-target main] [-dir .] [--continue | --abort]
  intake (list [-status STATUS] [-limit N] | show ID)
  fleet (status | logs ID)
  plugin (list [-all] | tools ID | call ID TOOL [-args JSON | -args-file PATH] [-approval-digest SHA256] | sources ID [-prefix PREFIX] [-cursor CURSOR] [-limit N] | fetch ID URI [-max-bytes N])
Use -body - to read stdin.`

var passthroughCommandHelp = map[string]string{
	"proposal": `Использование:
  vrn agent proposal -rev N -title TEXT -body TEXT [-row TEXT [-path PATH ...] [-check SCENARIO ...] ...]

Создаёт новое предложение. При указании -row/-path/-check добавляет в текст блок vrn-plan с черновиком плана для отдельного утверждения.

Основные флаги:
  -rev N             Актуальная ревизия снимка из brief (обязательно)
  -title TEXT        Заголовок предложения (обязательно)
  -body TEXT         Текст предложения или "-" для чтения из stdin (обязательно)
  -row TEXT          Описание части предлагаемого плана (повторяемый)
  -path PATH         Разрешённый относительный путь для текущей части (повторяемый, после -row)
  -check SCENARIO    Обязательная проверка сценария для текущей части (повторяемый, после -row)`,

	"plan": `Использование:
  vrn agent plan VRN-N -rev N -row TEXT [флаги]

Предлагает или заменяет план задачи (A2).

Основные флаги:
  -rev N             Актуальная ревизия снимка из brief/show (обязательно)
  -row TEXT          Описание части плана (повторяется для R1, R2, ...)
  -path PATH         Разрешённый путь записи для текущей части (повторяемый;
                     широкие каталоги с "/" возвращают предупреждение warnings)
  -source ID         Идентификатор исходного письма (по умолчанию из задачи)
  -depends REF       Зависимость части (например R1 или VRN-M:R1)
  -input VRN-M:R1    Вход из части другой задачи
  -check SCENARIO    Сценарий проверки части
  -change SLUG       Имя изменения OpenSpec (openspec/changes/<SLUG>)
  -draft DIR         Каталог черновика OpenSpec вне рабочей копии
  -spec FILE.md      Путь к спецификации
  -impact R1         Часть, затронутая обновлением плана
  -replace           Заменить существующий план новой редакцией`,
}

var passthroughCommandHelpEN = map[string]string{
	"proposal": `Usage:
  vrn agent proposal -rev N -title TEXT -body TEXT [-row TEXT [-path PATH ...] [-check SCENARIO ...] ...]

Creates a new proposal. When -row/-path/-check are provided, appends a vrn-plan draft block to the body for separate approval.

Flags:
  -rev N             Current snapshot revision from brief (required)
  -title TEXT        Proposal title (required)
  -body TEXT         Proposal body text or "-" to read from stdin (required)
  -row TEXT          Description of a proposed plan part (repeatable)
  -path PATH         Allowed relative write path for the current part (repeatable, after -row)
  -check SCENARIO    Required verification scenario for the current part (repeatable, after -row)`,

	"plan": `Usage:
  vrn agent plan VRN-N -rev N -row TEXT [flags]

Proposes or replaces a task plan (A2).

Flags:
  -rev N             Current snapshot revision from brief/show (required)
  -row TEXT          Plan part description (repeatable for R1, R2, ...)
  -path PATH         Allowed write path for the current part (repeatable;
                     broad directories ending with "/" return warnings)
  -source ID         Source letter identifier (defaults to the task source)
  -depends REF       Part dependency (for example R1 or VRN-M:R1)
  -input VRN-M:R1    Input artifact from another task part
  -check SCENARIO    Verification scenario for the part
  -change SLUG       OpenSpec change name (openspec/changes/<SLUG>)
  -draft DIR         External OpenSpec draft directory outside the working tree
  -spec FILE.md      Path to a specification file
  -impact R1         Part affected by the plan update
  -replace           Replace the existing plan with a new revision`,
}
