import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vitepress'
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
}

const here = path.dirname(fileURLToPath(import.meta.url))
const sidebarPath = path.join(here, 'generated-sidebar.json')

let generated: GeneratedSidebar = {
  guide: [],
  concepts: [],
  research: [],
  specs: [],
  adrs: [],
  dev: []
}
if (fs.existsSync(sidebarPath)) {
  generated = JSON.parse(fs.readFileSync(sidebarPath, 'utf8')) as GeneratedSidebar
}

const defaultGuideSidebar: SidebarItem[] = [
  { text: 'Быстрый старт', link: '/guide/getting-started' },
  { text: 'Приложение macOS (Vernier.app)', link: '/guide/macos-app' },
  { text: 'Рабочий стол и 4 пространства', link: '/guide/sliding-desk' },
  { text: 'Координатор и «Штаб»', link: '/guide/coordinator' },
  { text: 'Внешние сигналы и карантин', link: '/guide/external-signals' },
  { text: 'Справка CLI (vrn и vrn agent)', link: '/guide/cli' },
  { text: 'Загрузки и Releases', link: '/guide/downloads' }
]

export default withMermaid(
  defineConfig({
    srcDir: './content',
    base: '/vernier/',
    cleanUrls: true,
    lang: 'ru-RU',
    title: 'Vernier',
    description: 'Локальная разработка с ИИ-агентами. Установка Vernier, работа с Git, проверка изменений и архитектура проекта.',
    ignoreDeadLinks: false,
    head: [
      ['link', { rel: 'icon', type: 'image/svg+xml', href: '/vernier/logo.svg' }]
    ],

    themeConfig: {
      logo: '/logo.svg',
      siteTitle: 'Vernier',

      nav: [
        { text: 'Руководство', link: '/guide/getting-started' },
        { text: 'Концепции', link: '/concepts/overview' },
        { text: 'Исследования', link: '/research/' },
        { text: 'Архитектура', link: '/architecture/' },
        { text: 'OpenSpec', link: '/specs/' },
        { text: 'ADR', link: '/adr/' },
        { text: 'Разработка', link: '/dev/' }
      ],

      sidebar: [
        {
          text: 'Руководство',
          collapsed: false,
          items: generated.guide?.length ? generated.guide : defaultGuideSidebar
        },
        ...(generated.concepts?.length
          ? [
              {
                text: 'Концепции',
                collapsed: false,
                items: generated.concepts
              }
            ]
          : []),
        ...(generated.research?.length
          ? [
              {
                text: 'Исследования',
                collapsed: false,
                items: generated.research
              }
            ]
          : []),
        {
          text: 'Архитектура C4',
          items: [
            { text: 'Карта C4, компоненты и трассы', link: '/architecture/' }
          ]
        },
        {
          text: 'Для разработчиков',
          collapsed: false,
          items: generated.dev ?? []
        },
        {
          text: 'Спецификации OpenSpec',
          collapsed: false,
          items: [
            { text: 'Каталог спецификаций', link: '/specs/' },
            ...generated.specs
          ]
        },
        {
          text: 'Решения ADR',
          collapsed: false,
          items: [
            { text: `Реестр ADR (${generated.adrs.length})`, link: '/adr/' },
            ...generated.adrs
          ]
        }
      ],

      search: {
        provider: 'local',
        options: {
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
      },

      outline: {
        level: [2, 3],
        label: 'На этой странице'
      },

      docFooter: {
        prev: 'Назад',
        next: 'Далее'
      },

      darkModeSwitchLabel: 'Тема',
      lightModeSwitchTitle: 'Переключить на светлую тему',
      darkModeSwitchTitle: 'Переключить на тёмную тему',
      sidebarMenuLabel: 'Меню',
      returnToTopLabel: 'Наверх',

      socialLinks: [
        { icon: 'github', link: 'https://github.com/withvernier/vernier' }
      ],

      footer: {
        message: 'Документация собрана из исходников проекта',
        copyright: 'Vernier · withvernier/vernier'
      }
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
