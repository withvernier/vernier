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
	GuideBadge      string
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
	GuideTitles     [3]string    // getting-started, sliding-desk, coordinator
	Features        [4][3]string // title, details, link
}

var tier2GuideSlugs = [3]string{
	"getting-started",
	"sliding-desk",
	"coordinator",
}

var tier2Locales = []tier2LocaleSpec{
	{
		Code:            "zh",
		Lang:            "zh-CN",
		Label:           "简体中文",
		GuideBadge:      "指南",
		TitleTemplate:   "本地 AI 代理开发工作台 · SDD Harness",
		HeroText:        "面向 AI 编程代理的本地决策工作台",
		HeroTagline:     "先冻结 OpenSpec 计划，在独立 Git worktree 中隔离代理，并在合并前以独立测试证据审查差异。",
		StartButton:     "快速开始",
		DownloadButton:  "下载与安装 (EN)",
		ReleasesButton:  "GitHub Releases",
		SpacesHeading:   "Vernier 的四个核心空间",
		SpacesLead:      "在工作台（Desk）中做决策，在协调器对话（Coordinator Chat）中编排并行代理波次，在知识库（Knowledge）中查看活契约，在图谱（Graph）中追踪依赖与冲突。",
		QuickHeading:    "快速体验",
		QuickLead:       "运行零配置演示命令，在隔离的本地沙盒中体验 Sliding Desk 与 Control Level A0–A4 审批流：",
		GatesHeading:    "Control Level A0–A4 分级检查点",
		GatesLead:       "强制性 A0 检查（tree_sha、写入边界、密钥扫描、AST test-guard）自动完成，计划审批（A2）、关键变更（A3）与本地合并（A4）始终由开发者掌控。",
		TranslationNote: "核心入门指南已提供简体中文版本；完整深度文档、OpenSpec 与 ADR 当前提供 [English](/) 与 [Русский](/ru/) 版本。",
		GuideTitles:     [3]string{"快速开始", "Sliding Desk 与四个核心空间", "内置协调器与协调器对话"},
		Features: [4][3]string{
			{"Sliding Desk 工作台", "在同一视图中对照计划、Git 差异与独立测试证据，支持 Control Level A0–A4 分级审批。", "/zh/guide/sliding-desk"},
			{"原生 macOS 应用", "内置 vrn-desk 与 PostgreSQL 17 的 Vernier.app，支持多窗口隔离与菜单栏状态。", "/guide/macos-app"},
			{"协调器对话", "基于 MWIS 的无冲突并行波次、实时日志、CLI 代理配置与 Action Cards。", "/zh/guide/coordinator"},
			{"外部信号与隔离区", "通过 2D IFC 与 Graph Firewall 隔离邮件、Jira 与 MCP 信号，防止提示词注入。", "/guide/external-signals"},
		},
	},
	{
		Code:            "ja",
		Lang:            "ja-JP",
		Label:           "日本語",
		GuideBadge:      "ガイド",
		TitleTemplate:   "ローカル AI エージェント開発コックピット · SDD Harness",
		HeroText:        "AI コーディングエージェントのためのローカル意思決定コックピット",
		HeroTagline:     "コードの前に計画を固定し、独立した Git worktree でエージェントを隔離し、マージ前に独立した検証証跡とともに差分を確認します。",
		StartButton:     "クイックスタート",
		DownloadButton:  "ダウンロード (EN)",
		ReleasesButton:  "GitHub Releases",
		SpacesHeading:   "Vernier の 4 つの空間",
		SpacesLead:      "Desk で判断し、コーディネーターチャットで並列エージェント波を指揮し、Knowledge で生きた仕様を確認し、Graph で層をまたぐ依存と衝突を把握します。",
		QuickHeading:    "最初の一歩",
		QuickLead:       "ゼロ設定のデモを起動し、隔離されたサンドボックスで Sliding Desk と Control Level A0–A4 ゲートを体験してください：",
		GatesHeading:    "Control Level A0–A4 段階的チェックポイント",
		GatesLead:       "必須の tree_sha 検証・書き込み境界・シークレット検出・AST test-guard は A0 で自動実行され、計画承認（A2）・重要変更（A3）・ローカルマージ（A4）は人間が明示的に決定します。",
		TranslationNote: "主要なスタートガイドは日本語で利用できます。詳細なリファレンス・OpenSpec・ADR は [English](/) と [Русский](/ru/) で公開されています。",
		GuideTitles:     [3]string{"クイックスタート", "Sliding Desk と 4 つの空間", "内蔵コーディネーターとコーディネーターチャット"},
		Features: [4][3]string{
			{"Sliding Desk", "計画・差分・独立検証の結果を並べて比較し、Control Level A0–A4 ゲートで確実に承認できます。", "/ja/guide/sliding-desk"},
			{"ネイティブ macOS アプリ", "vrn-desk と PostgreSQL 17 を同梱した Vernier.app。マルチウィンドウ隔離と通知に対応。", "/guide/macos-app"},
			{"コーディネーターチャット", "MWIS による非競合ウェーブ実行、リアルタイムログ、CLI プロファイルと Action Cards。", "/ja/guide/coordinator"},
			{"外部シグナルと隔離", "2D IFC と Graph Firewall で .eml / Jira / MCP を隔離し、間接プロンプト注入を防ぎます。", "/guide/external-signals"},
		},
	},
	{
		Code:            "de",
		Lang:            "de-DE",
		Label:           "Deutsch",
		GuideBadge:      "Leitfaden",
		TitleTemplate:   "Lokales Entscheidungscockpit · SDD Harness",
		HeroText:        "Lokales Entscheidungscockpit für KI-Coding-Agenten",
		HeroTagline:     "Pläne vor dem Code einfrieren, Agenten in Git-Worktrees isolieren und Diffs vor dem Merge mit unabhängigen Testnachweisen prüfen.",
		StartButton:     "Erste Schritte",
		DownloadButton:  "Downloads (EN)",
		ReleasesButton:  "GitHub Releases",
		SpacesHeading:   "Die vier Bereiche von Vernier",
		SpacesLead:      "Entscheiden im Desk, parallele Agenten-Wellen im Koordinator-Chat steuern, lebende Verträge in Knowledge prüfen und Abhängigkeiten im Graph verfolgen.",
		QuickHeading:    "Erster Start",
		QuickLead:       "Starte die Zero-Config-Demo, um Sliding Desk und die Control Level A0–A4-Gates in einer isolierten Sandbox auszuprobieren:",
		GatesHeading:    "Abgestufte Control Level A0–A4-Checkpoints",
		GatesLead:       "Obligatorische deterministische Prüfungen (tree_sha, Schreibgrenzen, Secret-Scan, AST-test-guard) laufen automatisch in A0, während Planfreigabe (A2), kritische Änderungen (A3) und lokaler Merge (A4) beim Menschen bleiben.",
		TranslationNote: "Die Einstiegs-Leitfäden stehen auf Deutsch bereit; vollständige Referenzen, OpenSpec und ADRs sind auf [English](/) und [Русский](/ru/) verfügbar.",
		GuideTitles:     [3]string{"Erste Schritte", "Sliding Desk und die vier Bereiche", "Integrierter Koordinator und Koordinator-Chat"},
		Features: [4][3]string{
			{"Sliding Desk", "Pläne, Git-Diffs und isolierte Prüfnachweise nebeneinander vergleichen und gezielt freigeben.", "/de/guide/sliding-desk"},
			{"Native macOS-App", "Vernier.app mit eingebettetem vrn-desk und PostgreSQL 17, Multi-Window-Isolation und Mitteilungen.", "/guide/macos-app"},
			{"Koordinator-Chat", "Konfliktfreie MWIS-Agentenwellen, Live-Logs, CLI-Runner-Profile und Action Cards.", "/de/guide/coordinator"},
			{"Externe Signale & Quarantäne", "2D IFC und Graph Firewall isolieren .eml, Jira und MCP gegen Indirect Prompt Injection.", "/guide/external-signals"},
		},
	},
	{
		Code:            "es",
		Lang:            "es-ES",
		Label:           "Español",
		GuideBadge:      "Guía",
		TitleTemplate:   "Cabina local de decisiones · SDD Harness",
		HeroText:        "Cabina local de decisiones para agentes de programación IA",
		HeroTagline:     "Congela el plan antes del código, aísla a los agentes en Git worktrees y verifica diffs con evidencia independiente antes de fusionar.",
		StartButton:     "Primeros pasos",
		DownloadButton:  "Descargas (EN)",
		ReleasesButton:  "GitHub Releases",
		SpacesHeading:   "Los cuatro espacios de Vernier",
		SpacesLead:      "Decide en Desk, coordina oleadas paralelas en Chat con el Coordinador, consulta contratos vivos en Knowledge y analiza dependencias en Graph.",
		QuickHeading:    "Primera ejecución",
		QuickLead:       "Inicia la demo sin configuración para explorar Sliding Desk y los controles Control Level A0–A4 en un repositorio aislado:",
		GatesHeading:    "Puntos de control Control Level A0–A4",
		GatesLead:       "Las verificaciones deterministas obligatorias (tree_sha, alcance de escritura, secretos y AST test-guard) se ejecutan en A0; la aprobación de planes (A2), cambios críticos (A3) y fusión local (A4) permanecen bajo control humano.",
		TranslationNote: "Las guías iniciales están disponibles en español; la referencia técnica completa, OpenSpec y los ADR están en [English](/) y [Русский](/ru/).",
		GuideTitles:     [3]string{"Primeros pasos", "Sliding Desk y los cuatro espacios", "Coordinador integrado y Chat con el Coordinador"},
		Features: [4][3]string{
			{"Sliding Desk", "Compara planes, diffs y pruebas aisladas lado a lado con aceptación independiente por partes.", "/es/guide/sliding-desk"},
			{"App nativa de macOS", "Vernier.app con vrn-desk y PostgreSQL 17 integrados, aislamiento multiventana y notificaciones.", "/guide/macos-app"},
			{"Chat con el Coordinador", "Planificador MWIS sin conflictos, registros en vivo, perfiles CLI y Action Cards.", "/es/guide/coordinator"},
			{"Señales externas y cuarentena", "2D IFC y Graph Firewall aíslan .eml, Jira y MCP frente a inyecciones indirectas.", "/guide/external-signals"},
		},
	},
	{
		Code:            "fr",
		Lang:            "fr-FR",
		Label:           "Français",
		GuideBadge:      "Guide",
		TitleTemplate:   "Poste local de décision · SDD Harness",
		HeroText:        "Poste local de décision pour agents de développement IA",
		HeroTagline:     "Figez vos plans avant le code, isolez les agents dans des worktrees Git et vérifiez chaque diff avec des preuves indépendantes avant de fusionner.",
		StartButton:     "Démarrage rapide",
		DownloadButton:  "Téléchargements (EN)",
		ReleasesButton:  "GitHub Releases",
		SpacesHeading:   "Les quatre espaces de Vernier",
		SpacesLead:      "Décidez sur le Desk, orchestrez des vagues parallèles dans Chat Coordinateur, explorez vos contrats dans Knowledge et suivez les liens dans Graph.",
		QuickHeading:    "Premier lancement",
		QuickLead:       "Lancez la démo sans configuration pour découvrir Sliding Desk et les jalons Control Level A0–A4 dans un bac à sable isolé :",
		GatesHeading:    "Jalons gradués Control Level A0–A4",
		GatesLead:       "Les contrôles déterministes obligatoires (tree_sha, périmètre d'écriture, secrets, AST test-guard) tournent en A0 ; les plans (A2), changements critiques (A3) et fusions locales (A4) restent validés par l'humain.",
		TranslationNote: "Les guides de démarrage sont disponibles en français ; la référence complète, OpenSpec et les ADR sont proposés en [English](/) et en [Русский](/ru/).",
		GuideTitles:     [3]string{"Démarrage rapide", "Sliding Desk et les quatre espaces", "Coordinateur intégré et Chat Coordinateur"},
		Features: [4][3]string{
			{"Sliding Desk", "Comparez plans, diffs et preuves isolées côte à côte avec acceptation indépendante.", "/fr/guide/sliding-desk"},
			{"Application macOS native", "Vernier.app embarquant vrn-desk et PostgreSQL 17, isolation multi-fenêtres et notifications.", "/guide/macos-app"},
			{"Chat Coordinateur", "Vagues MWIS sans conflit de chemins, journaux en direct, profils CLI et Action Cards.", "/fr/guide/coordinator"},
			{"Signaux externes et quarantaine", "2D IFC et Graph Firewall isolent .eml, Jira et MCP contre les injections indirectes.", "/guide/external-signals"},
		},
	},
	{
		Code:            "ko",
		Lang:            "ko-KR",
		Label:           "한국어",
		GuideBadge:      "가이드",
		TitleTemplate:   "로컬 AI 에이전트 결정 콕핏 · SDD Harness",
		HeroText:        "AI 코딩 에이전트를 위한 로컬 의사결정 콕핏",
		HeroTagline:     "코드 작성 전 계획을 고정하고 독립된 Git worktree로 에이전트를 격리하며, 병합 전 독립 검증 증거와 함께 변경 사항을 검토합니다.",
		StartButton:     "시작하기",
		DownloadButton:  "다운로드 (EN)",
		ReleasesButton:  "GitHub Releases",
		SpacesHeading:   "Vernier의 4가지 공간",
		SpacesLead:      "Desk에서 의사결정하고, 코디네이터 채팅에서 병렬 에이전트 웨이브를 지휘하며, Knowledge에서 살아있는 계약을 확인하고, Graph에서 계층 간 충돌을 추적합니다.",
		QuickHeading:    "첫 실행",
		QuickLead:       "별도 설정 없이 데모를 실행해 격리된 샌드박스에서 Sliding Desk와 Control Level A0–A4 게이트를 체험해 보세요:",
		GatesHeading:    "Control Level A0–A4 단계별 체크포인트",
		GatesLead:       "필수 tree_sha 검증, 쓰기 범위, 시크릿 스캔, AST test-guard는 A0에서 자동 실행되며 계획 승인(A2), 중요 변경(A3), 로컬 병합(A4)은 개발자가 직접 승인합니다.",
		TranslationNote: "핵심 시작 가이드는 한국어로 제공되며, 상세 기술 레퍼런스·OpenSpec·ADR은 [English](/)와 [Русский](/ru/)로 제공됩니다.",
		GuideTitles:     [3]string{"시작하기", "Sliding Desk와 4가지 공간", "내장 코디네이터와 코디네이터 채팅"},
		Features: [4][3]string{
			{"Sliding Desk", "계획, Git diff, 독립 테스트 증거를 한 화면에서 비교하고 파트별로 승인합니다.", "/ko/guide/sliding-desk"},
			{"네이티브 macOS 앱", "vrn-desk와 PostgreSQL 17을 내장한 Vernier.app, 멀티 윈도우 격리 및 메뉴 막대 알림.", "/guide/macos-app"},
			{"코디네이터 채팅", "충돌 없는 MWIS 에이전트 웨이브, 실시간 로그, CLI 러너 프로필 및 Action Cards.", "/ko/guide/coordinator"},
			{"외부 신호 및 격리", "2D IFC와 Graph Firewall로 .eml, Jira, MCP 신호를 격리해 프롬프트 인젝션을 차단합니다.", "/guide/external-signals"},
		},
	},
	{
		Code:            "pt",
		Lang:            "pt-BR",
		Label:           "Português",
		GuideBadge:      "Guia",
		TitleTemplate:   "Cockpit local de decisões · SDD Harness",
		HeroText:        "Cockpit local de decisões para agentes de programação IA",
		HeroTagline:     "Congele o plano antes do código, isole agentes em Git worktrees e revise diffs com evidências independentes antes de fazer merge.",
		StartButton:     "Primeiros passos",
		DownloadButton:  "Downloads (EN)",
		ReleasesButton:  "GitHub Releases",
		SpacesHeading:   "Os quatro espaços do Vernier",
		SpacesLead:      "Decida no Desk, coordene ondas paralelas no Chat do Coordenador, consulte contratos vivos em Knowledge e rastreie dependências no Graph.",
		QuickHeading:    "Primeira execução",
		QuickLead:       "Execute a demonstração sem configuração para testar o Sliding Desk e os portões Control Level A0–A4 em um repositório isolado:",
		GatesHeading:    "Checkpoints graduais Control Level A0–A4",
		GatesLead:       "Verificações determinísticas obrigatórias (tree_sha, escopo de escrita, segredos e AST test-guard) rodam em A0; aprovação de plano (A2), mudanças críticas (A3) e merge local (A4) continuam sob controle humano.",
		TranslationNote: "Os guias iniciais estão disponíveis em português; a referência técnica completa, OpenSpec e ADRs seguem em [English](/) e [Русский](/ru/).",
		GuideTitles:     [3]string{"Primeiros passos", "Sliding Desk e os quatro espaços", "Coordenador integrado e Chat do Coordenador"},
		Features: [4][3]string{
			{"Sliding Desk", "Compare planos, diffs e evidências isoladas lado a lado com aceitação independente por parte.", "/pt/guide/sliding-desk"},
			{"App nativo macOS", "Vernier.app com vrn-desk e PostgreSQL 17 embutidos, isolamento multi-janela e notificações.", "/guide/macos-app"},
			{"Chat do Coordenador", "Ondas paralelas MWIS sem conflitos de caminho, logs ao vivo, perfis CLI e Action Cards.", "/pt/guide/coordinator"},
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
	data.tier2GuideSidebars = make(map[string][]VPSidebarItem, len(tier2Locales))

	for _, loc := range tier2LocaleSpecs() {
		written, items, err := writeVitePressTier2Guides(data, loc)
		if err != nil {
			return err
		}
		if len(items) > 0 {
			data.tier2GuideSidebars[loc.Code] = items
		}
		relPath := path.Join(loc.Code, "index.md")
		md := buildTier2LandingMD(loc, data.stats, releasesURL, written)
		if err := writeVitePressMD(data, relPath, md); err != nil {
			return err
		}
	}
	return nil
}

func writeVitePressTier2Guides(data *portalData, loc tier2LocaleSpec) (map[string]bool, []VPSidebarItem, error) {
	written := make(map[string]bool, len(tier2GuideSlugs))
	sidebar := make([]VPSidebarItem, 0, len(tier2GuideSlugs))

	for i, slug := range tier2GuideSlugs {
		srcRel := path.Join("docs/i18n", loc.Code, "guide", slug+".md")
		raw := readOptionalFile(filepath.Join(data.cfg.RootDir, filepath.FromSlash(srcRel)))
		if strings.TrimSpace(raw) == "" {
			continue
		}
		title := loc.GuideTitles[i]
		outRel := path.Join(loc.Code, "guide", slug+".md")
		link := "/" + loc.Code + "/guide/" + slug
		spec := devPageSpec{
			SrcRel:        srcRel,
			OutRel:        outRel,
			SidebarText:   title,
			Link:          link,
			FallbackTitle: title,
		}
		md := buildVitePressSectionPageMDLocale(spec, loc.GuideBadge, "tip", "Source", "", raw, data.lctx)
		if err := writeVitePressMD(data, outRel, md); err != nil {
			return nil, nil, err
		}
		written[slug] = true
		sidebar = append(sidebar, VPSidebarItem{
			Text: title,
			Link: link,
		})
	}
	return written, sidebar, nil
}

func tier2GuideLink(locCode, slug string, written map[string]bool) string {
	if written[slug] {
		return "/" + locCode + "/guide/" + slug
	}
	return "/guide/" + slug
}

func resolveTier2FeatureLink(locCode, rawLink string, written map[string]bool) string {
	prefix := "/" + locCode + "/guide/"
	if strings.HasPrefix(rawLink, prefix) {
		slug := strings.TrimPrefix(rawLink, prefix)
		return tier2GuideLink(locCode, slug, written)
	}
	return rawLink
}

func buildTier2LandingMD(loc tier2LocaleSpec, stats Stats, releasesURL string, written map[string]bool) string {
	startLink := tier2GuideLink(loc.Code, "getting-started", written)
	deskLink := tier2GuideLink(loc.Code, "sliding-desk", written)
	coordLink := tier2GuideLink(loc.Code, "coordinator", written)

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
	b.WriteString("      link: " + yamlQuote(startLink) + "\n")
	b.WriteString("    - theme: alt\n")
	b.WriteString("      text: " + yamlQuote(loc.DownloadButton) + "\n")
	b.WriteString("      link: /guide/downloads\n")
	b.WriteString("    - theme: alt\n")
	b.WriteString("      text: " + yamlQuote(loc.ReleasesButton) + "\n")
	b.WriteString("      link: " + yamlQuote(releasesURL) + "\n")
	b.WriteString("features:\n")
	for _, f := range loc.Features {
		link := resolveTier2FeatureLink(loc.Code, f[2], written)
		b.WriteString("  - title: " + yamlQuote(f[0]) + "\n")
		b.WriteString("    details: " + yamlQuote(f[1]) + "\n")
		b.WriteString("    link: " + yamlQuote(link) + "\n")
	}
	b.WriteString("---\n\n")

	b.WriteString("## " + loc.SpacesHeading + "\n\n")
	b.WriteString(loc.SpacesLead + "\n\n")
	b.WriteString("## " + loc.QuickHeading + "\n\n")
	b.WriteString(loc.QuickLead + "\n\n")
	b.WriteString("```sh\nvrn demo --open\n```\n\n")
	b.WriteString("## " + loc.GatesHeading + "\n\n")
	b.WriteString(loc.GatesLead + "\n\n")
	b.WriteString(fmt.Sprintf("- [%s](%s) · [%s](%s) · [%s](%s) · [Downloads](/guide/downloads) · [CLI Reference](/guide/cli)\n",
		loc.GuideTitles[0], startLink, loc.GuideTitles[1], deskLink, loc.GuideTitles[2], coordLink))
	b.WriteString(fmt.Sprintf("- [Concepts Overview](/concepts/overview) · [C4 Architecture](/architecture/) · [OpenSpec (%d)](/specs/) · [ADRs (%d)](/adr/)\n\n", stats.SpecCount, stats.ADRCount))
	b.WriteString("> [!NOTE]\n")
	b.WriteString("> " + loc.TranslationNote + "\n")
	return b.String()
}
