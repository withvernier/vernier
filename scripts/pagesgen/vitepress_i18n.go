//go:build pagesgen

package pagesgen

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

type tier2LocaleSpec struct {
	Code            string
	Lang            string
	Label           string
	TitleTemplate   string
	HeroText        string
	HeroTagline     string
	StartButton     string
	DownloadButton  string
	ReleasesButton  string
	SpacesHeading   string
	SpacesLead      string
	QuickHeading    string
	QuickLead       string
	GatesHeading    string
	GatesLead       string
	TranslationNote string
	Features        [4][3]string // title, details, link
}

var tier2Locales = []tier2LocaleSpec{
		{
			Code:            "zh",
			Lang:            "zh-CN",
			Label:           "简体中文",
			TitleTemplate:   "本地 AI 代理开发工作台 · SDD Harness",
			HeroText:        "面向 AI 编程代理的本地决策工作台",
			HeroTagline:     "先冻结 OpenSpec 计划，在独立 Git worktree 中隔离代理，并在合并前以独立测试证据审查差异。",
			StartButton:     "快速开始 (EN)",
			DownloadButton:  "下载与安装 (EN)",
			ReleasesButton:  "GitHub Releases",
			SpacesHeading:   "Vernier 的四个核心空间",
			SpacesLead:      "在工作台（Desk）中做决策，在指挥部（HQ）中编排并行代理波次，在知识库（Knowledge）中查看活契约，在图谱（Graph）中追踪依赖与冲突。",
			QuickHeading:    "快速体验",
			QuickLead:       "运行零配置演示命令，在隔离的本地沙盒中体验 Sliding Desk 与 L0–L4 审批流：",
			GatesHeading:    "L0–L4 分级检查点",
			GatesLead:       "常规检查（tree_sha、写入边界、密钥扫描、AST test-guard）自动完成，计划审批（L2）、关键变更（L3）与本地合并（L4）始终由开发者掌控。",
			TranslationNote: "完整指南当前提供 [English](/) 与 [Русский](/ru/) 版本；更多简体中文文档将在后续波次中持续补充。",
			Features: [4][3]string{
				{"Sliding Desk 工作台", "在同一视图中对照计划、Git 差异与独立测试证据，支持 L0–L4 分级审批。", "/guide/sliding-desk"},
				{"原生 macOS 应用", "内置 vrn-desk 与 PostgreSQL 17 的 Vernier.app，支持多窗口隔离与菜单栏状态。", "/guide/macos-app"},
				{"指挥部与协调器 (HQ)", "基于 MWIS 的无冲突并行波次、实时日志、CLI 代理配置与 Action Cards。", "/guide/coordinator"},
				{"外部信号与隔离区", "通过 2D IFC 与 Graph Firewall 隔离邮件、Jira 与 MCP 信号，防止提示词注入。", "/guide/external-signals"},
			},
		},
		{
			Code:            "ja",
			Lang:            "ja-JP",
			Label:           "日本語",
			TitleTemplate:   "ローカル AI エージェント開発コックピット · SDD Harness",
			HeroText:        "AI コーディングエージェントのためのローカル意思決定コックピット",
			HeroTagline:     "コードの前に計画を固定し、独立した Git worktree でエージェントを隔離し、マージ前に独立した検証証跡とともに差分を確認します。",
			StartButton:     "クイックスタート (EN)",
			DownloadButton:  "ダウンロード (EN)",
			ReleasesButton:  "GitHub Releases",
			SpacesHeading:   "Vernier の 4 つの空間",
			SpacesLead:      "Desk で判断し、HQ で並列エージェント波を指揮し、Knowledge で生きた仕様を確認し、Graph で層をまたぐ依存と衝突を把握します。",
			QuickHeading:    "最初の一歩",
			QuickLead:       "ゼロ設定のデモを起動し、隔離されたサンドボックスで Sliding Desk と L0–L4 ゲートを体験してください：",
			GatesHeading:    "L0–L4 段階的チェックポイント",
			GatesLead:       "tree_sha 検証・書き込み境界・シークレット検出・AST test-guard は L0 で自動実行され、計画承認（L2）・重要変更（L3）・ローカルマージ（L4）は人間が明示的に決定します。",
			TranslationNote: "完全版ドキュメントは現在 [English](/) と [Русский](/ru/) で公開されています。日本語ガイドは今後のウェーブで順次拡充予定です。",
			Features: [4][3]string{
				{"Sliding Desk", "計画・差分・独立検証の結果を並べて比較し、L0–L4 ゲートで確実に承認できます。", "/guide/sliding-desk"},
				{"ネイティブ macOS アプリ", "vrn-desk と PostgreSQL 17 を同梱した Vernier.app。マルチウィンドウ隔離と通知に対応。", "/guide/macos-app"},
				{"HQ とコーディネーター", "MWIS による非競合ウェーブ実行、リアルタイムログ、CLI プロファイルと Action Cards。", "/guide/coordinator"},
				{"外部シグナルと隔離", "2D IFC と Graph Firewall で .eml / Jira / MCP を隔離し、間接プロンプト注入を防ぎます。", "/guide/external-signals"},
			},
		},
		{
			Code:            "de",
			Lang:            "de-DE",
			Label:           "Deutsch",
			TitleTemplate:   "Lokales Entscheidungscockpit · SDD Harness",
			HeroText:        "Lokales Entscheidungscockpit für KI-Coding-Agenten",
			HeroTagline:     "Pläne vor dem Code einfrieren, Agenten in Git-Worktrees isolieren und Diffs vor dem Merge mit unabhängigen Testnachweisen prüfen.",
			StartButton:     "Erste Schritte (EN)",
			DownloadButton:  "Downloads (EN)",
			ReleasesButton:  "GitHub Releases",
			SpacesHeading:   "Die vier Bereiche von Vernier",
			SpacesLead:      "Entscheiden im Desk, parallele Agenten-Wellen im HQ steuern, lebende Verträge in Knowledge prüfen und Abhängigkeiten im Graph verfolgen.",
			QuickHeading:    "Erster Start",
			QuickLead:       "Starte die Zero-Config-Demo, um Sliding Desk und die L0–L4-Gates in einer isolierten Sandbox auszuprobieren:",
			GatesHeading:    "Abgestufte L0–L4-Checkpoints",
			GatesLead:       "Deterministische Prüfungen (tree_sha, Schreibgrenzen, Secret-Scan, AST-test-guard) laufen automatisch in L0, während Planfreigabe (L2), kritische Änderungen (L3) und lokaler Merge (L4) beim Menschen bleiben.",
			TranslationNote: "Die vollständige Dokumentation ist derzeit auf [English](/) und [Русский](/ru/) verfügbar; weitere deutsche Leitfäden folgen in den nächsten Wellen.",
			Features: [4][3]string{
				{"Sliding Desk", "Pläne, Git-Diffs und isolierte Prüfnachweise nebeneinander vergleichen und gezielt freigeben.", "/guide/sliding-desk"},
				{"Native macOS-App", "Vernier.app mit eingebettetem vrn-desk und PostgreSQL 17, Multi-Window-Isolation und Mitteilungen.", "/guide/macos-app"},
				{"HQ & Koordinator", "Konfliktfreie MWIS-Agentenwellen, Live-Logs, CLI-Runner-Profile und Action Cards.", "/guide/coordinator"},
				{"Externe Signale & Quarantäne", "2D IFC und Graph Firewall isolieren .eml, Jira und MCP gegen Indirect Prompt Injection.", "/guide/external-signals"},
			},
		},
		{
			Code:            "es",
			Lang:            "es-ES",
			Label:           "Español",
			TitleTemplate:   "Cabina local de decisiones · SDD Harness",
			HeroText:        "Cabina local de decisiones para agentes de programación IA",
			HeroTagline:     "Congela el plan antes del código, aísla a los agentes en Git worktrees y verifica diffs con evidencia independiente antes de fusionar.",
			StartButton:     "Primeros pasos (EN)",
			DownloadButton:  "Descargas (EN)",
			ReleasesButton:  "GitHub Releases",
			SpacesHeading:   "Los cuatro espacios de Vernier",
			SpacesLead:      "Decide en Desk, coordina oleadas paralelas en HQ, consulta contratos vivos en Knowledge y analiza dependencias en Graph.",
			QuickHeading:    "Primera ejecución",
			QuickLead:       "Inicia la demo sin configuración para explorar Sliding Desk y los controles L0–L4 en un repositorio aislado:",
			GatesHeading:    "Puntos de control L0–L4",
			GatesLead:       "Las verificaciones deterministas (tree_sha, alcance de escritura, secretos y AST test-guard) se ejecutan en L0; la aprobación de planes (L2), cambios críticos (L3) y fusión local (L4) permanecen bajo control humano.",
			TranslationNote: "La documentación completa está disponible en [English](/) y [Русский](/ru/); las guías completas en español se ampliarán en las próximas oleadas.",
			Features: [4][3]string{
				{"Sliding Desk", "Compara planes, diffs y pruebas aisladas lado a lado con aceptación independiente por partes.", "/guide/sliding-desk"},
				{"App nativa de macOS", "Vernier.app con vrn-desk y PostgreSQL 17 integrados, aislamiento multiventana y notificaciones.", "/guide/macos-app"},
				{"HQ y Coordinador", "Planificador MWIS sin conflictos, registros en vivo, perfiles CLI y Action Cards.", "/guide/coordinator"},
				{"Señales externas y cuarentena", "2D IFC y Graph Firewall aíslan .eml, Jira y MCP frente a inyecciones indirectas.", "/guide/external-signals"},
			},
		},
		{
			Code:            "fr",
			Lang:            "fr-FR",
			Label:           "Français",
			TitleTemplate:   "Poste local de décision · SDD Harness",
			HeroText:        "Poste local de décision pour agents de développement IA",
			HeroTagline:     "Figez vos plans avant le code, isolez les agents dans des worktrees Git et vérifiez chaque diff avec des preuves indépendantes avant de fusionner.",
			StartButton:     "Démarrage rapide (EN)",
			DownloadButton:  "Téléchargements (EN)",
			ReleasesButton:  "GitHub Releases",
			SpacesHeading:   "Les quatre espaces de Vernier",
			SpacesLead:      "Décidez sur le Desk, orchestrez des vagues parallèles dans HQ, explorez vos contrats dans Knowledge et suivez les liens dans Graph.",
			QuickHeading:    "Premier lancement",
			QuickLead:       "Lancez la démo sans configuration pour découvrir Sliding Desk et les jalons L0–L4 dans un bac à sable isolé :",
			GatesHeading:    "Jalons gradués L0–L4",
			GatesLead:       "Les contrôles déterministes (tree_sha, périmètre d'écriture, secrets, AST test-guard) tournent en L0 ; les plans (L2), changements critiques (L3) et fusions locales (L4) restent validés par l'humain.",
			TranslationNote: "La documentation complète est actuellement disponible en [English](/) et en [Русский](/ru/) ; les guides en français seront étendus lors des prochaines vagues.",
			Features: [4][3]string{
				{"Sliding Desk", "Comparez plans, diffs et preuves isolées côte à côte avec acceptation indépendante.", "/guide/sliding-desk"},
				{"Application macOS native", "Vernier.app embarquant vrn-desk et PostgreSQL 17, isolation multi-fenêtres et notifications.", "/guide/macos-app"},
				{"HQ et Coordinateur", "Vagues MWIS sans conflit de chemins, journaux en direct, profils CLI et Action Cards.", "/guide/coordinator"},
				{"Signaux externes et quarantaine", "2D IFC et Graph Firewall isolent .eml, Jira et MCP contre les injections indirectes.", "/guide/external-signals"},
			},
		},
		{
			Code:            "ko",
			Lang:            "ko-KR",
			Label:           "한국어",
			TitleTemplate:   "로컬 AI 에이전트 결정 콕핏 · SDD Harness",
			HeroText:        "AI 코딩 에이전트를 위한 로컬 의사결정 콕핏",
			HeroTagline:     "코드 작성 전 계획을 고정하고 독립된 Git worktree로 에이전트를 격리하며, 병합 전 독립 검증 증거와 함께 변경 사항을 검토합니다.",
			StartButton:     "시작하기 (EN)",
			DownloadButton:  "다운로드 (EN)",
			ReleasesButton:  "GitHub Releases",
			SpacesHeading:   "Vernier의 4가지 공간",
			SpacesLead:      "Desk에서 의사결정하고, HQ에서 병렬 에이전트 웨이브를 지휘하며, Knowledge에서 살아있는 계약을 확인하고, Graph에서 계층 간 충돌을 추적합니다.",
			QuickHeading:    "첫 실행",
			QuickLead:       "별도 설정 없이 데모를 실행해 격리된 샌드박스에서 Sliding Desk와 L0–L4 게이트를 체험해 보세요:",
			GatesHeading:    "L0–L4 단계별 체크포인트",
			GatesLead:       "tree_sha 검증, 쓰기 범위, 시크릿 스캔, AST test-guard는 L0에서 자동 실행되며 계획 승인(L2), 중요 변경(L3), 로컬 병합(L4)은 개발자가 직접 승인합니다.",
			TranslationNote: "전체 문서는 현재 [English](/)와 [Русский](/ru/)로 제공되며, 한국어 전체 가이드는 후속 웨이브에서 확장될 예정입니다.",
			Features: [4][3]string{
				{"Sliding Desk", "계획, Git diff, 독립 테스트 증거를 한 화면에서 비교하고 파트별로 승인합니다.", "/guide/sliding-desk"},
				{"네이티브 macOS 앱", "vrn-desk와 PostgreSQL 17을 내장한 Vernier.app, 멀티 윈도우 격리 및 메뉴 막대 알림.", "/guide/macos-app"},
				{"HQ 및 코디네이터", "충돌 없는 MWIS 에이전트 웨이브, 실시간 로그, CLI 러너 프로필 및 Action Cards.", "/guide/coordinator"},
				{"외부 신호 및 격리", "2D IFC와 Graph Firewall로 .eml, Jira, MCP 신호를 격리해 프롬프트 인젝션을 차단합니다.", "/guide/external-signals"},
			},
		},
		{
			Code:            "pt",
			Lang:            "pt-BR",
			Label:           "Português",
			TitleTemplate:   "Cockpit local de decisões · SDD Harness",
			HeroText:        "Cockpit local de decisões para agentes de programação IA",
			HeroTagline:     "Congele o plano antes do código, isole agentes em Git worktrees e revise diffs com evidências independentes antes de fazer merge.",
			StartButton:     "Primeiros passos (EN)",
			DownloadButton:  "Downloads (EN)",
			ReleasesButton:  "GitHub Releases",
			SpacesHeading:   "Os quatro espaços do Vernier",
			SpacesLead:      "Decida no Desk, coordene ondas paralelas no HQ, consulte contratos vivos em Knowledge e rastreie dependências no Graph.",
			QuickHeading:    "Primeira execução",
			QuickLead:       "Execute a demonstração sem configuração para testar o Sliding Desk e os portões L0–L4 em um repositório isolado:",
			GatesHeading:    "Checkpoints graduais L0–L4",
			GatesLead:       "Verificações determinísticas (tree_sha, escopo de escrita, segredos e AST test-guard) rodam em L0; aprovação de plano (L2), mudanças críticas (L3) e merge local (L4) continuam sob controle humano.",
			TranslationNote: "A documentação completa está disponível em [English](/) e [Русский](/ru/); os guias completos em português serão expandidos nas próximas ondas.",
			Features: [4][3]string{
				{"Sliding Desk", "Compare planos, diffs e evidências isoladas lado a lado com aceitação independente por parte.", "/guide/sliding-desk"},
				{"App nativo macOS", "Vernier.app com vrn-desk e PostgreSQL 17 embutidos, isolamento multi-janela e notificações.", "/guide/macos-app"},
				{"HQ e Coordenador", "Ondas paralelas MWIS sem conflitos de caminho, logs ao vivo, perfis CLI e Action Cards.", "/guide/coordinator"},
				{"Sinais externos e quarentena", "2D IFC e Graph Firewall isolam .eml, Jira e MCP contra injeção indireta de prompts.", "/guide/external-signals"},
			},
		},
	}

func tier2LocaleSpecs() []tier2LocaleSpec {
	return tier2Locales
}

func writeVitePressLocalePages(data *portalData) error {
	if err := writeVitePressRussianPages(data); err != nil {
		return err
	}
	return writeVitePressTier2LandingPages(data)
}

func writeVitePressRussianPages(data *portalData) error {
	if err := writeVitePressMD(data, "ru/index.md", buildVitePressHomeMD(data.arch, data.stats, data.lctx)); err != nil {
		return err
	}

	gSpecs := guidePageSpecs()
	data.ruGuideSidebar = make([]VPSidebarItem, 0, len(gSpecs)+2)
	for _, spec := range gSpecs {
		ruSpec := spec
		ruSpec.OutRel = path.Join("ru", spec.OutRel)
		ruSpec.Link = "/ru" + spec.Link
		raw := readOptionalFile(filepath.Join(data.cfg.RootDir, filepath.FromSlash(spec.SrcRel)))
		if strings.TrimSpace(raw) != "" {
			md := buildVitePressSectionPageMDLocale(ruSpec, "Руководство", "tip", "Исходник", "/ru", raw, data.lctx)
			if err := writeVitePressMD(data, ruSpec.OutRel, md); err != nil {
				return err
			}
			data.ruGuideSidebar = append(data.ruGuideSidebar, VPSidebarItem{
				Text: ruSpec.SidebarText,
				Link: ruSpec.Link,
			})
			continue
		}
		if spec.SrcRel == "docs/guide/getting-started.md" {
			if err := writeVitePressMD(data, ruSpec.OutRel, buildVitePressGettingStartedMD(data.stats, data.lctx)); err != nil {
				return err
			}
			data.ruGuideSidebar = append(data.ruGuideSidebar, VPSidebarItem{
				Text: ruSpec.SidebarText,
				Link: ruSpec.Link,
			})
		}
	}

	if err := writeVitePressMD(data, "ru/guide/cli.md", buildVitePressCLIMD(data.agentMD, data.lctx)); err != nil {
		return err
	}
	data.ruGuideSidebar = append(data.ruGuideSidebar, VPSidebarItem{
		Text: "Справка CLI (vrn и vrn agent)",
		Link: "/ru/guide/cli",
	})

	if err := writeVitePressMD(data, "ru/guide/downloads.md", buildVitePressDownloadsMD(data.cfg.GitHubRepo, data.changelogMD, data.lctx)); err != nil {
		return err
	}
	data.ruGuideSidebar = append(data.ruGuideSidebar, VPSidebarItem{
		Text: "Загрузки и Releases",
		Link: "/ru/guide/downloads",
	})

	cSpecs := conceptPageSpecs()
	data.ruConceptsSidebar = make([]VPSidebarItem, 0, len(cSpecs))
	for _, spec := range cSpecs {
		raw := readOptionalFile(filepath.Join(data.cfg.RootDir, filepath.FromSlash(spec.SrcRel)))
		if strings.TrimSpace(raw) == "" {
			continue
		}
		ruSpec := spec
		ruSpec.OutRel = path.Join("ru", spec.OutRel)
		ruSpec.Link = "/ru" + spec.Link
		md := buildVitePressSectionPageMDLocale(ruSpec, "Концепции", "info", "Исходник", "/ru", raw, data.lctx)
		if err := writeVitePressMD(data, ruSpec.OutRel, md); err != nil {
			return err
		}
		data.ruConceptsSidebar = append(data.ruConceptsSidebar, VPSidebarItem{
			Text: ruSpec.SidebarText,
			Link: ruSpec.Link,
		})
	}
	return nil
}

func writeVitePressTier2LandingPages(data *portalData) error {
	releasesURL := "https://github.com/" + data.lctx.GitHubRepo + "/releases"
	for _, loc := range tier2LocaleSpecs() {
		relPath := path.Join(loc.Code, "index.md")
		md := buildTier2LandingMD(loc, data.stats, releasesURL)
		if err := writeVitePressMD(data, relPath, md); err != nil {
			return err
		}
	}
	return nil
}

func buildTier2LandingMD(loc tier2LocaleSpec, stats Stats, releasesURL string) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("layout: home\n")
	b.WriteString("title: Vernier\n")
	b.WriteString("titleTemplate: " + yamlQuote(loc.TitleTemplate) + "\n")
	b.WriteString("hero:\n")
	b.WriteString("  name: Vernier\n")
	b.WriteString("  text: " + yamlQuote(loc.HeroText) + "\n")
	b.WriteString("  tagline: " + yamlQuote(loc.HeroTagline) + "\n")
	b.WriteString("  actions:\n")
	b.WriteString("    - theme: brand\n")
	b.WriteString("      text: " + yamlQuote(loc.StartButton) + "\n")
	b.WriteString("      link: /guide/getting-started\n")
	b.WriteString("    - theme: alt\n")
	b.WriteString("      text: " + yamlQuote(loc.DownloadButton) + "\n")
	b.WriteString("      link: /guide/downloads\n")
	b.WriteString("    - theme: alt\n")
	b.WriteString("      text: " + yamlQuote(loc.ReleasesButton) + "\n")
	b.WriteString("      link: " + yamlQuote(releasesURL) + "\n")
	b.WriteString("features:\n")
	for _, f := range loc.Features {
		b.WriteString("  - title: " + yamlQuote(f[0]) + "\n")
		b.WriteString("    details: " + yamlQuote(f[1]) + "\n")
		b.WriteString("    link: " + yamlQuote(f[2]) + "\n")
	}
	b.WriteString("---\n\n")

	b.WriteString("## " + loc.SpacesHeading + "\n\n")
	b.WriteString(loc.SpacesLead + "\n\n")
	b.WriteString("## " + loc.QuickHeading + "\n\n")
	b.WriteString(loc.QuickLead + "\n\n")
	b.WriteString("```sh\nvrn demo --open\n```\n\n")
	b.WriteString("## " + loc.GatesHeading + "\n\n")
	b.WriteString(loc.GatesLead + "\n\n")
	b.WriteString(fmt.Sprintf("- [Getting Started](/guide/getting-started) · [Downloads](/guide/downloads) · [CLI Reference](/guide/cli)\n"))
	b.WriteString(fmt.Sprintf("- [Concepts Overview](/concepts/overview) · [C4 Architecture](/architecture/) · [OpenSpec (%d)](/specs/) · [ADRs (%d)](/adr/)\n\n", stats.SpecCount, stats.ADRCount))
	b.WriteString("> [!NOTE]\n")
	b.WriteString("> " + loc.TranslationNote + "\n")
	return b.String()
}
