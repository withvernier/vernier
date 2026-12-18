import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineConfig, type DefaultTheme, type LocaleSpecificConfig } from 'vitepress'
import { withMermaid } from 'vitepress-plugin-mermaid'

interface SidebarItem {
  text: string
  link: string
}

interface GeneratedSidebar {
  guide?: SidebarItem[]
  concepts?: SidebarItem[]
  research?: SidebarItem[]
  specs: SidebarItem[]
  adrs: SidebarItem[]
  dev?: SidebarItem[]
  ruGuide?: SidebarItem[]
  ruConcepts?: SidebarItem[]
  tier2Guides?: Record<string, SidebarItem[]>
}

const here = path.dirname(fileURLToPath(import.meta.url))
const sidebarPath = path.join(here, 'generated-sidebar.json')

let generated: GeneratedSidebar = {
  guide: [],
  concepts: [],
  research: [],
  specs: [],
  adrs: [],
  dev: [],
  ruGuide: [],
  ruConcepts: [],
  tier2Guides: {}
}
if (fs.existsSync(sidebarPath)) {
  generated = JSON.parse(fs.readFileSync(sidebarPath, 'utf8')) as GeneratedSidebar
}

const defaultEnGuideSidebar: SidebarItem[] = [
  { text: 'Getting Started', link: '/guide/getting-started' },
  { text: 'macOS App (Vernier.app)', link: '/guide/macos-app' },
  { text: 'Sliding Desk & Four Spaces', link: '/guide/sliding-desk' },
  { text: 'Coordinator & HQ', link: '/guide/coordinator' },
  { text: 'External Signals & Quarantine', link: '/guide/external-signals' },
  { text: 'CLI Reference (vrn & vrn agent)', link: '/guide/cli' },
  { text: 'Downloads & Releases', link: '/guide/downloads' }
]

const defaultRuGuideSidebar: SidebarItem[] = [
  { text: 'Быстрый старт', link: '/ru/guide/getting-started' },
  { text: 'Приложение macOS (Vernier.app)', link: '/ru/guide/macos-app' },
  { text: 'Рабочий стол и 4 пространства', link: '/ru/guide/sliding-desk' },
  { text: 'Координатор и «Штаб»', link: '/ru/guide/coordinator' },
  { text: 'Внешние сигналы и карантин', link: '/ru/guide/external-signals' },
  { text: 'Справка CLI (vrn и vrn agent)', link: '/ru/guide/cli' },
  { text: 'Загрузки и Releases', link: '/ru/guide/downloads' }
]

function buildEnglishSidebar(): DefaultTheme.SidebarItem[] {
  return [
    {
      text: 'Guide',
      collapsed: false,
      items: generated.guide?.length ? generated.guide : defaultEnGuideSidebar
    },
    ...(generated.concepts?.length
      ? [{ text: 'Concepts', collapsed: false, items: generated.concepts }]
      : []),
    ...(generated.research?.length
      ? [{ text: 'Research', collapsed: false, items: generated.research }]
      : []),
    {
      text: 'C4 Architecture',
      items: [{ text: 'C4 Map, Components & Traces', link: '/architecture/' }]
    },
    {
      text: 'For Developers',
      collapsed: false,
      items: generated.dev ?? []
    },
    {
      text: 'OpenSpec Specifications',
      collapsed: false,
      items: [{ text: 'Specification Catalog', link: '/specs/' }, ...generated.specs]
    },
    {
      text: 'ADR Decisions',
      collapsed: false,
      items: [
        { text: `ADR Registry (${generated.adrs.length})`, link: '/adr/' },
        ...generated.adrs
      ]
    }
  ]
}

function buildRussianSidebar(): DefaultTheme.SidebarItem[] {
  return [
    {
      text: 'Руководство',
      collapsed: false,
      items: generated.ruGuide?.length ? generated.ruGuide : defaultRuGuideSidebar
    },
    ...(generated.ruConcepts?.length
      ? [{ text: 'Концепции', collapsed: false, items: generated.ruConcepts }]
      : []),
    ...(generated.research?.length
      ? [{ text: 'Исследования', collapsed: false, items: generated.research }]
      : []),
    {
      text: 'Архитектура C4',
      items: [{ text: 'Карта C4, компоненты и трассы', link: '/architecture/' }]
    },
    {
      text: 'Для разработчиков',
      collapsed: false,
      items: generated.dev ?? []
    },
    {
      text: 'Спецификации OpenSpec',
      collapsed: false,
      items: [{ text: 'Каталог спецификаций', link: '/specs/' }, ...generated.specs]
    },
    {
      text: 'Решения ADR',
      collapsed: false,
      items: [
        { text: `Реестр ADR (${generated.adrs.length})`, link: '/adr/' },
        ...generated.adrs
      ]
    }
  ]
}

interface Tier2NavLabels {
  guide: string
  gettingStarted: string
  slidingDesk: string
  coordinator: string
  downloads: string
  concepts: string
  architecture: string
  specs: string
  adr: string
  footer: string
}

const tier2SupplementalGuideLinks: SidebarItem[] = [
  { text: 'Downloads & Releases (EN)', link: '/guide/downloads' },
  { text: 'macOS App (Vernier.app) (EN)', link: '/guide/macos-app' },
  { text: 'External Signals & Quarantine (EN)', link: '/guide/external-signals' },
  { text: 'CLI Reference (vrn & vrn agent) (EN)', link: '/guide/cli' }
]

function buildTier2Sidebar(code: string, labels: Tier2NavLabels): DefaultTheme.SidebarItem[] {
  const defaultLocalizedGuides: SidebarItem[] = [
    { text: labels.gettingStarted, link: `/${code}/guide/getting-started` },
    { text: labels.slidingDesk, link: `/${code}/guide/sliding-desk` },
    { text: labels.coordinator, link: `/${code}/guide/coordinator` }
  ]
  const localizedGuides = generated.tier2Guides?.[code]?.length
    ? generated.tier2Guides[code]
    : defaultLocalizedGuides

  return [
    {
      text: labels.guide,
      collapsed: false,
      items: [...localizedGuides, ...tier2SupplementalGuideLinks]
    },
    ...(generated.concepts?.length
      ? [{ text: `${labels.concepts} (EN)`, collapsed: true, items: generated.concepts }]
      : []),
    ...(generated.research?.length
      ? [{ text: 'Research (EN)', collapsed: true, items: generated.research }]
      : []),
    {
      text: `${labels.architecture} (EN)`,
      items: [{ text: 'C4 Map, Components & Traces', link: '/architecture/' }]
    },
    {
      text: 'For Developers (EN)',
      collapsed: true,
      items: generated.dev ?? []
    },
    {
      text: `${labels.specs} (EN)`,
      collapsed: true,
      items: [{ text: 'Specification Catalog', link: '/specs/' }, ...generated.specs]
    },
    {
      text: `${labels.adr} (EN)`,
      collapsed: true,
      items: [
        { text: `ADR Registry (${generated.adrs.length})`, link: '/adr/' },
        ...generated.adrs
      ]
    }
  ]
}

function buildTier2Locale(
  code: string,
  label: string,
  lang: string,
  description: string,
  labels: Tier2NavLabels
): LocaleSpecificConfig<DefaultTheme.Config> & { label: string; link: string } {
  return {
    label,
    lang,
    link: `/${code}/`,
    title: 'Vernier',
    description,
    themeConfig: {
      nav: [
        { text: labels.guide, link: `/${code}/guide/getting-started` },
        { text: labels.downloads, link: '/guide/downloads' },
        { text: labels.concepts, link: '/concepts/overview' },
        { text: labels.architecture, link: '/architecture/' },
        { text: labels.specs, link: '/specs/' },
        { text: labels.adr, link: '/adr/' }
      ],
      sidebar: buildTier2Sidebar(code, labels),
      footer: {
        message: labels.footer,
        copyright: 'Vernier · withvernier/vernier'
      }
    }
  }
}

export default withMermaid(
  defineConfig({
    srcDir: './content',
    base: '/vernier/',
    cleanUrls: true,
    title: 'Vernier',
    description:
      'Local-first Spec-Driven Development harness and Decision Cockpit for AI coding agents.',
    ignoreDeadLinks: false,
    head: [
      ['link', { rel: 'icon', type: 'image/svg+xml', href: '/vernier/logo.svg' }]
    ],

    locales: {
      root: {
        label: 'English',
        lang: 'en-US',
        title: 'Vernier',
        description:
          'Local-first Spec-Driven Development harness and Decision Cockpit for AI coding agents.',
        themeConfig: {
          nav: [
            { text: 'Guide', link: '/guide/getting-started' },
            { text: 'Concepts', link: '/concepts/overview' },
            { text: 'Research', link: '/research/' },
            { text: 'Architecture', link: '/architecture/' },
            { text: 'OpenSpec', link: '/specs/' },
            { text: 'ADR', link: '/adr/' },
            { text: 'Developers', link: '/dev/' }
          ],
          sidebar: buildEnglishSidebar(),
          outline: { level: [2, 3], label: 'On this page' },
          docFooter: { prev: 'Previous', next: 'Next' },
          footer: {
            message: 'Documentation generated from project sources',
            copyright: 'Vernier · withvernier/vernier'
          }
        }
      },

      ru: {
        label: 'Русский',
        lang: 'ru-RU',
        link: '/ru/',
        title: 'Vernier',
        description:
          'Локальная разработка с ИИ-агентами. Установка Vernier, работа с Git, проверка изменений и архитектура проекта.',
        themeConfig: {
          nav: [
            { text: 'Руководство', link: '/ru/guide/getting-started' },
            { text: 'Концепции', link: '/ru/concepts/overview' },
            { text: 'Исследования', link: '/research/' },
            { text: 'Архитектура', link: '/architecture/' },
            { text: 'OpenSpec', link: '/specs/' },
            { text: 'ADR', link: '/adr/' },
            { text: 'Разработка', link: '/dev/' }
          ],
          sidebar: buildRussianSidebar(),
          outline: { level: [2, 3], label: 'На этой странице' },
          docFooter: { prev: 'Назад', next: 'Далее' },
          darkModeSwitchLabel: 'Тема',
          lightModeSwitchTitle: 'Переключить на светлую тему',
          darkModeSwitchTitle: 'Переключить на тёмную тему',
          sidebarMenuLabel: 'Меню',
          returnToTopLabel: 'Наверх',
          footer: {
            message: 'Документация собрана из исходников проекта',
            copyright: 'Vernier · withvernier/vernier'
          }
        }
      },

      zh: buildTier2Locale(
        'zh',
        '简体中文',
        'zh-CN',
        '面向 AI 编程代理的本地决策工作台与规范驱动开发框架。',
        {
          guide: '指南',
          gettingStarted: '快速开始',
          slidingDesk: 'Sliding Desk 与四个核心空间',
          coordinator: '内置协调器与指挥部 (HQ)',
          downloads: '下载',
          concepts: '核心概念',
          architecture: '架构',
          specs: 'OpenSpec',
          adr: 'ADR',
          footer: '文档由项目源码自动生成'
        }
      ),
      ja: buildTier2Locale(
        'ja',
        '日本語',
        'ja-JP',
        'AI コーディングエージェント向けのローカル意思決定コックピットと仕様駆動開発ハーネス。',
        {
          guide: 'ガイド',
          gettingStarted: 'クイックスタート',
          slidingDesk: 'Sliding Desk と 4 つの空間',
          coordinator: '内蔵コーディネーターと HQ',
          downloads: 'ダウンロード',
          concepts: 'コンセプト',
          architecture: 'アーキテクチャ',
          specs: 'OpenSpec',
          adr: 'ADR',
          footer: 'プロジェクトのソースから自動生成されたドキュメント'
        }
      ),
      de: buildTier2Locale(
        'de',
        'Deutsch',
        'de-DE',
        'Lokales Entscheidungscockpit und Spec-Driven Development Harness für KI-Coding-Agenten.',
        {
          guide: 'Leitfaden',
          gettingStarted: 'Erste Schritte',
          slidingDesk: 'Sliding Desk und die vier Bereiche',
          coordinator: 'Integrierter Koordinator und HQ',
          downloads: 'Downloads',
          concepts: 'Konzepte',
          architecture: 'Architektur',
          specs: 'OpenSpec',
          adr: 'ADR',
          footer: 'Dokumentation direkt aus den Projektquellen generiert'
        }
      ),
      es: buildTier2Locale(
        'es',
        'Español',
        'es-ES',
        'Cabina local de decisiones y harness Spec-Driven Development para agentes de programación IA.',
        {
          guide: 'Guía',
          gettingStarted: 'Primeros pasos',
          slidingDesk: 'Sliding Desk y los cuatro espacios',
          coordinator: 'Coordinador integrado y HQ',
          downloads: 'Descargas',
          concepts: 'Conceptos',
          architecture: 'Arquitectura',
          specs: 'OpenSpec',
          adr: 'ADR',
          footer: 'Documentación generada a partir de las fuentes del proyecto'
        }
      ),
      fr: buildTier2Locale(
        'fr',
        'Français',
        'fr-FR',
        'Poste local de décision et harnais Spec-Driven Development pour agents de développement IA.',
        {
          guide: 'Guide',
          gettingStarted: 'Démarrage rapide',
          slidingDesk: 'Sliding Desk et les quatre espaces',
          coordinator: 'Coordinateur intégré et HQ',
          downloads: 'Téléchargements',
          concepts: 'Concepts',
          architecture: 'Architecture',
          specs: 'OpenSpec',
          adr: 'ADR',
          footer: 'Documentation générée depuis les sources du projet'
        }
      ),
      ko: buildTier2Locale(
        'ko',
        '한국어',
        'ko-KR',
        'AI 코딩 에이전트를 위한 로컬 의사결정 콕핏 및 명세 기반 개발 하네스.',
        {
          guide: '가이드',
          gettingStarted: '시작하기',
          slidingDesk: 'Sliding Desk와 4가지 공간',
          coordinator: '내장 코디네이터와 HQ',
          downloads: '다운로드',
          concepts: '핵심 개념',
          architecture: '아키텍처',
          specs: 'OpenSpec',
          adr: 'ADR',
          footer: '프로젝트 소스에서 자동 생성된 문서'
        }
      ),
      pt: buildTier2Locale(
        'pt',
        'Português',
        'pt-BR',
        'Cockpit local de decisões e harness Spec-Driven Development para agentes de programação IA.',
        {
          guide: 'Guia',
          gettingStarted: 'Primeiros passos',
          slidingDesk: 'Sliding Desk e os quatro espaços',
          coordinator: 'Coordenador integrado e HQ',
          downloads: 'Downloads',
          concepts: 'Conceitos',
          architecture: 'Arquitetura',
          specs: 'OpenSpec',
          adr: 'ADR',
          footer: 'Documentação gerada diretamente a partir dos fontes do projeto'
        }
      )
    },

    themeConfig: {
      logo: '/logo.svg',
      siteTitle: 'Vernier',

      search: {
        provider: 'local',
        options: {
          locales: {
            ru: {
              translations: {
                button: {
                  buttonText: 'Поиск',
                  buttonAriaLabel: 'Поиск по документации'
                },
                modal: {
                  displayDetails: 'Показать подробный список',
                  resetButtonTitle: 'Сбросить поиск',
                  backButtonTitle: 'Закрыть поиск',
                  noResultsText: 'Ничего не найдено по запросу',
                  footer: {
                    selectText: 'выбрать',
                    selectKeyAriaLabel: 'Enter',
                    navigateText: 'переход',
                    navigateUpKeyAriaLabel: 'Стрелка вверх',
                    navigateDownKeyAriaLabel: 'Стрелка вниз',
                    closeText: 'закрыть',
                    closeKeyAriaLabel: 'Escape'
                  }
                }
              }
            }
          }
        }
      },

      socialLinks: [
        { icon: 'github', link: 'https://github.com/withvernier/vernier' }
      ]
    },

    mermaid: {
      securityLevel: 'loose',
      flowchart: {
        htmlLabels: true,
        curve: 'basis',
        nodeSpacing: 22,
        rankSpacing: 42,
        padding: 10
      },
      themeVariables: {
        fontSize: '13px'
      }
    }
  })
)
