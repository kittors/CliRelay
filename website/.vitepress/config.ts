import { defineConfig, type DefaultTheme } from "vitepress";
import { repositoryLinks } from "./repositoryLinks";
import { drawnGlyphs } from "./theme/marks";

const REPOSITORY = "https://github.com/kittors/CliRelay";
/** 换成自己的域名时，这里改成 "/"，sitemap 的地址一起改。 */
const BASE = "/CliRelay/";
const SITE = "https://kittors.github.io";

type Group = [title: string, pages: [path: string, title: string][]];

/** 三个栏目共用一棵目录树：读者先认出自己是哪种人，再往下找。 */
const sidebar = (prefix: string, groups: Group[]): DefaultTheme.SidebarItem[] =>
  groups.map(([text, pages]) => ({
    text,
    items: pages.map(([path, title]) => ({ text: title, link: `${prefix}${path}` })),
  }));

const zhSidebar = sidebar("/", [
  [
    "先看这里",
    [
      ["start/quick-start", "快速开始"],
      ["start/people", "谁用什么登录"],
    ],
  ],
  [
    "我只是用",
    [
      ["use/portal", "用户门户与 Key 查询"],
      ["use/tools", "接入 Claude Code、Codex 等"],
    ],
  ],
  [
    "我管后台",
    [
      ["admin/roles", "后台成员与角色"],
      ["admin/portal-users", "建门户用户并发给对方"],
      ["admin/registration", "注册与邀请码"],
      ["admin/quota-templates", "额度模板"],
      ["admin/portal-settings", "门户设置"],
      ["admin/tutorials", "使用教程"],
      ["admin/announcements", "公告"],
      ["admin/upstreams", "接入上游"],
      ["admin/routing", "渠道分组与调度"],
      ["admin/observe", "监控、日志与告警"],
      ["admin/tenants", "租户：建好并交给对方"],
    ],
  ],
  [
    "我要部署",
    [
      ["deploy/docker", "Docker Compose 与备份"],
      ["deploy/upgrade", "升级与面板版本"],
      ["deploy/reverse-proxy", "反向代理与 HTTPS"],
      ["deploy/production-checklist", "生产检查清单"],
      ["deploy/multi-instance", "多实例部署"],
      ["deploy/postgres-redis", "PostgreSQL 与 Redis"],
    ],
  ],
  [
    "出了问题",
    [
      ["help/faq", "常见问题"],
      ["help/errors", "错误码"],
    ],
  ],
  [
    "参考",
    [
      ["reference/permissions", "权限码"],
      ["reference/config", "配置项"],
      ["reference/codex-model-catalog", "Codex 模型目录接口"],
      ["reference/sdk-usage", "SDK 使用"],
      ["reference/sdk-advanced", "SDK 进阶"],
      ["reference/sdk-access", "SDK 鉴权"],
      ["reference/sdk-watcher", "SDK 监听"],
    ],
  ],
]);

const enSidebar = sidebar("/en/", [
  [
    "Start here",
    [
      ["start/quick-start", "Quick start"],
      ["start/people", "Who signs in where"],
    ],
  ],
  [
    "I just use it",
    [
      ["use/portal", "User portal and key lookup"],
      ["use/tools", "Claude Code, Codex and others"],
    ],
  ],
  [
    "I run the panel",
    [
      ["admin/roles", "Admin members and roles"],
      ["admin/portal-users", "Add a portal user"],
      ["admin/registration", "Sign-up and invites"],
      ["admin/quota-templates", "Quota templates"],
      ["admin/portal-settings", "Portal settings"],
      ["admin/tutorials", "Guides"],
      ["admin/announcements", "Announcements"],
      ["admin/upstreams", "Connect upstreams"],
      ["admin/routing", "Channel groups and scheduling"],
      ["admin/observe", "Monitoring, logs and alerts"],
      ["admin/tenants", "Tenants: create and hand over"],
    ],
  ],
  [
    "I deploy it",
    [
      ["deploy/docker", "Docker Compose and backups"],
      ["deploy/upgrade", "Upgrades and panel versions"],
      ["deploy/reverse-proxy", "Reverse proxy and HTTPS"],
      ["deploy/production-checklist", "Production checklist"],
      ["deploy/multi-instance", "Multi-instance deployment"],
      ["deploy/postgres-redis", "PostgreSQL and Redis"],
    ],
  ],
  [
    "Something is wrong",
    [
      ["help/faq", "Common questions"],
      ["help/errors", "Error codes"],
    ],
  ],
  [
    "Reference",
    [
      ["reference/permissions", "Permission codes"],
      ["reference/config", "Configuration keys"],
      ["reference/codex-model-catalog", "Codex model catalog endpoint"],
      ["reference/sdk-usage", "SDK usage"],
      ["reference/sdk-advanced", "SDK advanced"],
      ["reference/sdk-access", "SDK access"],
      ["reference/sdk-watcher", "SDK watcher"],
    ],
  ],
]);

export default defineConfig({
  base: BASE,
  title: "CliRelay",
  lastUpdated: true,
  cleanUrls: true,
  sitemap: { hostname: `${SITE}${BASE}` },
  head: [["link", { rel: "icon", type: "image/svg+xml", href: `${BASE}logo.svg` }]],
  markdown: { config: (md) => md.use(repositoryLinks, REPOSITORY).use(drawnGlyphs) },
  themeConfig: {
    logo: "/logo.svg",
    socialLinks: [{ icon: "github", link: REPOSITORY }],
    search: {
      provider: "local",
      options: {
        locales: {
          root: {
            translations: {
              button: { buttonText: "搜索", buttonAriaLabel: "搜索文档" },
              modal: {
                displayDetails: "显示详细列表",
                resetButtonTitle: "清空",
                backButtonTitle: "关闭",
                noResultsText: "没有找到",
                footer: { selectText: "打开", navigateText: "上下选择", closeText: "关闭" },
              },
            },
          },
        },
      },
    },
  },
  locales: {
    root: {
      label: "简体中文",
      lang: "zh-CN",
      description: "私有部署的 AI 网关：安装、接入、角色权限、额度与排障。",
      themeConfig: {
        nav: [
          { text: "快速开始", link: "/start/quick-start" },
          { text: "我只是用", link: "/use/portal" },
          { text: "我管后台", link: "/admin/roles" },
          { text: "我要部署", link: "/deploy/docker" },
          { text: "出了问题", link: "/help/faq" },
          { text: "版本发布", link: `${REPOSITORY}/releases` },
        ],
        sidebar: zhSidebar,
        outline: { level: [2, 3], label: "本页目录" },
        docFooter: { prev: "上一页", next: "下一页" },
        lastUpdated: { text: "最后更新" },
        editLink: { pattern: `${REPOSITORY}/edit/dev/website/:path`, text: "改进这一页" },
        darkModeSwitchLabel: "外观",
        lightModeSwitchTitle: "切换到浅色",
        darkModeSwitchTitle: "切换到深色",
        sidebarMenuLabel: "目录",
        returnToTopLabel: "回到顶部",
        langMenuLabel: "切换语言",
        skipToContentLabel: "跳到正文",
        notFound: {
          title: "没有这一页",
          quote: "地址可能改过。从首页或者搜索里找找看。",
          linkLabel: "回到首页",
          linkText: "回到首页",
        },
      },
    },
    en: {
      label: "English",
      lang: "en",
      description: "A self-hosted AI gateway: install, connect, roles, quotas and troubleshooting.",
      themeConfig: {
        nav: [
          { text: "Quick start", link: "/en/start/quick-start" },
          { text: "I just use it", link: "/en/use/portal" },
          { text: "I run the panel", link: "/en/admin/roles" },
          { text: "I deploy it", link: "/en/deploy/docker" },
          { text: "Help", link: "/en/help/faq" },
          { text: "Releases", link: `${REPOSITORY}/releases` },
        ],
        sidebar: enSidebar,
        outline: { level: [2, 3] },
        editLink: { pattern: `${REPOSITORY}/edit/dev/website/:path`, text: "Improve this page" },
      },
    },
  },
});
