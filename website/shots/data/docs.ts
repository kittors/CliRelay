/** 文档图里要用到、又和当前版本接口对应的几块数据：门户功能、角色、建用户、模拟请求、请求详情。 */
import { readFileSync } from "node:fs";
import * as X from "./panel.ts";

export const VERSION = "v0.7.13";
const iso = (offset: number) => new Date(X.NOW + offset).toISOString();
const H = 3600e3;
const DAY = 24 * H;

// ── 门户功能 ──
const REQUIRES: Record<string, string> = {
  "account-pools": "service-status",
  "reset-periods": "account-pools",
  "key-limits": "manage-keys",
  "key-templates": "key-limits",
};
const DEFAULTS: Record<string, boolean> = {
  "today-usage": true,
  "requests-left": true,
  balance: true,
  "request-costs": true,
  models: true,
  "setup-guide": true,
  "service-status": true,
  "account-pools": true,
  "reset-periods": false,
  "quota-resets": true,
  "manage-keys": true,
  "key-limits": true,
  "key-templates": true,
  "privacy-masking": true,
  billing: true,
};
/** Key 查询页那一套：账号池和重置消息只给登录的人看。 */
const KEY_DEFAULTS: Record<string, boolean> = {
  models: true,
  "setup-guide": true,
  "today-usage": true,
  "requests-left": true,
  balance: true,
  "request-costs": true,
  "service-status": true,
  "account-pools": false,
  "reset-periods": false,
  "quota-resets": false,
};
const switches = () =>
  Object.entries(DEFAULTS).map(([id, on]) => ({ id, default: on, requires: REQUIRES[id] }));

/** 「客服」模板不给自己管理 Key，其余都跟着门户设置。 */
const EXCEPTIONS: Record<string, Record<string, boolean>> = { p3: { "manage-keys": false } };

const portalAccess = () => ({
  features: switches().map((item) => ({
    ...item,
    key_default: KEY_DEFAULTS[item.id],
    ready: item.id !== "billing",
    missing: item.id === "billing" ? "switch" : undefined,
    exceptions: Object.fromEntries(
      Object.entries(EXCEPTIONS).flatMap(([profile, own]) =>
        item.id in own ? [[profile, own[item.id]]] : [],
      ),
    ),
  })),
  profiles: X.profiles.map((profile) => ({ id: profile.id, name: profile.name, accounts: 3 })),
  unbound_accounts: 0,
});

/** 「客服」模板的一个人：Key 由模板管着，余额只对他藏起来。 */
const OWN: Record<string, boolean> = { balance: false };
const userAccess = () => ({
  profile_id: "p3",
  profile_name: "Support desk",
  features: [
    ...switches().map((item) => {
      const inherited = EXCEPTIONS.p3?.[item.id] ?? item.default;
      const layer = item.id in EXCEPTIONS.p3! ? "profile" : "tenant";
      const keysOff = item.id === "key-limits" || item.id === "key-templates";
      return {
        id: item.id,
        requires: item.requires,
        allowed: (OWN[item.id] ?? inherited) && !keysOff && item.id !== "billing",
        source: keysOff ? "profile" : item.id in OWN ? "account" : layer,
        blocked_by: keysOff ? "manage-keys" : undefined,
        missing: item.id === "billing" ? "switch" : undefined,
        own: OWN[item.id],
        inherited,
        inherited_from: layer,
      };
    }),
    { id: "sensitive-words", allowed: true, source: "tenant" },
  ],
});

/** 一把 Key 的门户设置：跟着 Key 查询页，只有余额单独藏起来。 */
const keyAccess = () => ({
  profile_id: "",
  profile_name: "",
  account_id: X.endUsers[0]!.id,
  account_name: X.endUsers[0]!.display_name,
  features: switches().flatMap(({ id, requires }) =>
    id in KEY_DEFAULTS
      ? [
          {
            id,
            requires,
            allowed: OWN[id] ?? KEY_DEFAULTS[id],
            source: id in OWN ? "key" : "keys",
            own: OWN[id],
            inherited: KEY_DEFAULTS[id],
            inherited_from: "keys",
          },
        ]
      : [],
  ),
});

// ── 公告 ──
const words = (
  id: string,
  status: string,
  title: string,
  body: string,
  starts: number,
  ends: number | undefined,
  extra: Record<string, unknown> = {},
) => ({
  id,
  status,
  title,
  body,
  level: "normal",
  audience: "everyone",
  account_ids: [],
  key_ids: [],
  starts_at: iso(starts),
  ends_at: ends === undefined ? undefined : iso(ends),
  revised_at: iso(starts),
  created_by: "Maya Patel",
  created_at: iso(starts - H),
  updated_by: "Maya Patel",
  updated_at: iso(starts - H),
  version: 1,
  ...extra,
});
const announcements = () => ({
  items: [
    words("n1", "live", "Maintenance tonight", "10 minutes from 23:00. Requests will fail meanwhile.", -2 * H, 12.7 * H, {
      level: "important",
    }),
    words("n2", "live", "", "Your trial was extended to the end of January.", -20 * H, undefined, {
      audience: "selected",
      account_ids: ["eu1", "eu3"],
    }),
    words("n3", "scheduled", "Holiday hours", "Support answers more slowly from January 1 to 3.", 3.2 * DAY, 6.5 * DAY, {
      audience: "accounts",
      created_by: "Priya Nair",
    }),
    words("n4", "over", "New models", "gpt-6-astra is open to everybody.", -6 * DAY, -3 * DAY),
  ],
  title_max: 60,
  body_max: 2000,
  selected_max: 500,
});
const recipients = () => ({
  accounts: X.endUsers.map((user) => ({ id: user.id, username: user.username, display_name: user.display_name })),
  keys: X.endUsers.slice(0, 6).map((user, i) => ({ id: `k${i}`, name: `${user.display_name} · Laptop`, account_id: user.id })),
});

// ── 租户的管理员账号 ──
const ADMINS: [string, string, number | null][] = [
  ["maya", "Maya Patel", -0.4 * H],
  ["yusuf", "Yusuf Demir", -26 * H],
  ["tomas", "Tomas Vega", -5 * H],
  ["nora", "Nora Lind", null],
  ["wendy", "Wendy Zhou", -6 * DAY],
  ["admin", "Super Administrator", -0.1 * H],
];
const tenants = () =>
  X.tenants.map((tenant, i) => {
    const [username, display_name, last] = ADMINS[i % ADMINS.length]!;
    return {
      ...tenant,
      admins: [
        { id: `ta${i}`, username, display_name, status: "active", version: 1, last_login_at: last === null ? null : iso(last) },
      ],
    };
  });

// ── 后台成员与角色：五个现成的角色和它们的权限，直接读文档站用的那份对照表 ──
const table = readFileSync(new URL("../../reference/permissions.md", import.meta.url), "utf8")
  .split("## 平台级")[0]!
  .split("\n")
  .filter((line) => line.startsWith("| `"))
  .map((line) => line.split("|").map((cell) => cell.trim()));
/** 表头：权限码、能做什么、用户运营、渠道维护、财务、只读观察。 */
const granted = (column?: number) =>
  table
    .filter((cells) => column === undefined || cells[column] !== "")
    .map((cells) => cells[1]!.replaceAll("`", ""));
const ROLE_PERMISSIONS = {
  tenant_admin: granted(),
  tenant_operator: granted(3),
  tenant_channels: granted(4),
  tenant_finance: granted(5),
  tenant_viewer: granted(6),
};

const role = (id: string, code: string, permissions: string[]) => ({
  id,
  tenant_id: X.tenants[0]!.id,
  code,
  name: code,
  description: "",
  scope: "tenant",
  system_protected: true,
  permissions,
  version: 1,
});
export const roles = Object.entries(ROLE_PERMISSIONS).map(([code, list], i) =>
  role(`r${i + 1}`, code, list),
);
export const users = X.users.map((user) => {
  const index = Math.min(4, Math.max(0, Number(user.role_ids[0]!.slice(1)) - 1));
  return { ...user, role_ids: [roles[index]!.id], role_codes: [roles[index]!.code] };
});

// ── 检查更新 ──
const NOTES = {
  zh: "## 这一版有什么\n\n- 门户设置重新设计，左边开关、右边就是用户看到的画面\n- 额度模板可以决定门户里给哪些功能\n- 五个现成的后台角色，不用自己勾权限",
  en: "## What is new\n\n- Portal settings redesigned: switches on the left, what users see on the right\n- Quota templates can decide which portal features people get\n- Five ready-made admin roles, no ticking of permissions",
};
export const update = (available: boolean, lang: string) => ({
  enabled: true,
  current_version: available ? "v0.7.10" : VERSION,
  latest_version: VERSION,
  current_ui_version: "v0.8.17",
  latest_ui_version: "v0.8.17",
  target_channel: "main",
  docker_image: "ghcr.io/kittors/clirelay",
  docker_tag: "latest",
  release_tag: VERSION,
  release_name: VERSION,
  release_notes: lang === "zh" ? NOTES.zh : NOTES.en,
  release_url: "https://github.com/kittors/CliRelay/releases",
  release_published_at: iso(-3 * H),
  update_available: available,
  updater_available: true,
  updater_health_status: "healthy",
});

// ── 请求日志的筛选条件：每个值后面带请求数和费用 ──
const share = (total: number, count: number) => {
  const weights = Array.from({ length: count }, (_, i) => 1 / (i + 1.4));
  const sum = weights.reduce((a, b) => a + b, 0);
  return weights.map((weight) => (total * weight) / sum);
};
const facet = (names: string[]) => {
  const requests = share(X.logs.total, names.length);
  const cost = share(X.logs.stats.total_cost, names.length);
  return Object.fromEntries(
    names.map((name, i) => [name, { requests: Math.round(requests[i]!), cost: cost[i]! }]),
  );
};
export const logs = () => {
  const keys = X.people.slice(0, 9).map(([, name], i) => ({ id: `k${i}`, name: `${name} · Laptop` }));
  return {
    ...X.logs,
    capabilities: { ...X.logs.capabilities, "request-log-facet-totals": true },
    filters: {
      ...X.logs.filters,
      api_key_ids: keys.map((key) => key.id),
      api_key_id_names: Object.fromEntries(keys.map((key) => [key.id, key.name])),
      totals: {
        api_key_ids: facet(keys.map((key) => key.id)),
        models: facet(X.logs.filters.models),
        channels: facet(X.logs.filters.channels),
        client_names: facet(X.logs.filters.client_names),
      },
    },
  };
};

// ── 模拟请求 ──
const credential = (id: string, label: string, extra = {}) => ({
  "auth-id": id,
  label,
  provider: "codex",
  weight: 1,
  "in-flight": 0,
  "load-ratio": 0,
  ...extra,
});
const simulation = () => ({
  "api-key": { id: "k0", name: "Alice Chen · Laptop" },
  endpoint: "chat-completions",
  "requested-model": "gpt-5.6-sol",
  "route-path": "/coding",
  stages: [
    "auth",
    "route",
    "channel-group",
    "quota",
    "model-policy",
    "model-gate",
    "system-prompt",
    "handler",
  ].map((name) => ({ name, outcome: "passed" })),
  route: { "route-path": "/coding", group: "coding", fallback: "none" },
  model: "gpt-5.6-sol",
  selection: {
    model: "gpt-5.6-sol",
    "model-key": "gpt-5.6-sol",
    providers: ["codex"],
    groups: [
      {
        name: "coding",
        distribution: "least-load",
        sticky: true,
        credentials: [
          credential("a1", "team-a@example.com", { attempt: 1, "in-flight": 1, "load-ratio": 0.18, score: 0.21 }),
          credential("a2", "team-b@example.com", { attempt: 2, "in-flight": 2, "load-ratio": 0.46, score: 0.6 }),
          credential("a7", "ci@example.com", {
            blocked: "cooldown",
            "blocked-until": iso(0.6 * H),
            "block-cause": "rate_limited",
            "block-http-status": 429,
          }),
          credential("a3", "research@example.com", {
            provider: "claude",
            excluded: "model",
            "model-excluded-by": ["coding"],
          }),
        ],
      },
    ],
    attempts: [
      { "auth-id": "a1", group: "coding", "upstream-model": "gpt-5.6-sol" },
      { "auth-id": "a2", group: "coding", "upstream-model": "gpt-5.6-sol" },
    ],
  },
});

// ── 建用户后弹出的账号信息：密码和 Key 是一眼能看出来的假值 ──
const created = (lang: string) => ({
  user: {
    ...X.endUsers[0]!,
    id: "eu-new",
    username: "alice",
    display_name: lang === "zh" ? "林一" : "Alice Chen",
    must_change_password: true,
    last_login_at: null,
  },
  generated_password: "Sample-Password-1",
  default_api_key: {
    id: "k-new",
    name: "default",
    key: "sk-XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX",
    key_masked: "sk-sam••••••0000",
  },
});

const features = {
  "portal-features": true,
  "access-policy": true,
  "billing-rates": true,
  "portal-subjects": true,
  "portal-appearance": true,
  "quota-grants": true,
  "rate-schedules": true,
  "rate-utc-offset-minutes": 480,
};
/** 加额度时看到的：总共给了多少、用了多少。用户给了 $1,500；叫 Codex 的那把 Key 另外封顶 $60。 */
const standing = (kind: string, id: string) => {
  const matrix = (cost: number, requests: number, tokens: number, day = 0) => ({
    cost: { "5h": 0, day, week: 0, month: 0, lifetime: cost },
    requests: { "5h": 0, day: 0, week: 0, month: 0, lifetime: requests },
    tokens: { "5h": 0, day: 0, week: 0, month: 0, lifetime: tokens },
  });
  const user = X.endUsers.find((item) => item.id === id) ?? X.endUsers[0]!;
  const spent = user["lifetime-spending-used"];
  const account = { limits: matrix(Math.ceil((spent * 1.06) / 10) * 10, 0, 0), used: matrix(spent, 8420, 1_260_000_000) };
  if (kind === "end-users") return account;
  return {
    limits: matrix(id === "k3" ? 60 : 0, 0, 0),
    used: matrix(id === "k3" ? 52.05 : 98.4, 640, 82_000_000),
    account: { id: user.id, name: user.display_name, ...account },
  };
};
/** 一个用户的三把 Key：第二把单独打了折，其余跟着他用的倍率走。 */
const userKeys = (owner: string) => {
  const key = (id: string, name: string, masked: string, today: number, total: number, more: object = {}) => ({
    id,
    tenant_id: X.tenants[0]!.id,
    end_user_id: owner,
    name,
    key_masked: masked,
    disabled: false,
    is_default: id === "k1",
    created_at: iso(-40 * DAY),
    "daily-spending-used": today,
    "lifetime-spending-used": total,
    "quota-limits": {},
    "quota-usage": { total: { cost: { day: today, lifetime: total } }, rules: [] },
    "model-rules": [],
    ...more,
  });
  return [
    key("k1", "MacBook", "sk-9fK2••••••a81f", 12.6, 262.8),
    key("k2", "Server", "sk-Qe71••••••77c0", 4.31, 98.4, { pricing: { rate: 0.5 } }),
    key("k3", "Codex", "sk-L0pd••••••e42b", 1.51, 12.05, { "quota-limits": { cost: { day: 5, month: 80 } } }),
  ];
};
/** 门户的外观。改了的只在那一张图里算数，不记着，免得串到下一张。 */
const LOOK = {
  keys_view: "cards",
  density: "comfortable",
  text_size: "standard",
  width: "standard",
  key: { density: "comfortable", text_size: "large", width: "standard" },
};
/** 按倍率收费的那几处：研发模板打六折、夜里三折、工作日白天八折，Claude 和生图单独定。 */
const PRICING: Record<string, unknown> = {
  p1: {
    rate: 0.6,
    schedule: [
      { days: [1, 2, 3, 4, 5], from: "09:00", to: "18:00", rate: 0.8 },
      { from: "23:00", to: "07:00", rate: 0.3 },
    ],
    "model-rates": [
      { id: "m1", models: ["claude-opus-*"], rate: 1 },
      { id: "m2", models: ["series:claude"], rate: 0.8 },
      { id: "m3", models: ["tag:image"], rate: 1.5 },
    ],
  },
  p2: { rate: 0.6, "model-rates": [{ id: "m1", models: ["series:claude"], rate: 0.8 }] },
};

// ── 使用教程：两篇自带的，一篇自己写的 ──
export const tutorial = (lang: string) => {
  const zh = lang === "zh";
  return {
    id: "3f1c8a52-7d0e-4a4b-9f63-2b8c1d5e7a90",
    title: zh ? "新同事第一天" : "Your first day",
    summary: zh ? "公司电脑上要装的东西，还有遇到问题找谁。" : "What to install on a company laptop, and who to ask.",
    body: zh
      ? "## 领一台电脑\n\n找 IT 领电脑，用工作邮箱登录。\n\n## 接上 Codex\n\n{{import:magpie}}\n\n```text 地址\n{{base_url}}\n```\n\n## 找谁帮忙\n\n在群里喊一声就行。"
      : "## Get a laptop\n\nIT hands them out. Sign in with your work email.\n\n## Connect Codex\n\n{{import:magpie}}\n\n```text Address\n{{base_url}}\n```\n\n## Who to ask\n\nPost in the team channel.",
    created_by: "admin",
    created_at: iso(-9 * DAY),
    updated_by: "admin",
    updated_at: iso(-2 * DAY),
    version: 3,
  };
};
const tutorialLibrary = (lang: string) => ({
  items: [tutorial(lang)],
  selection: { account: ["builtin:magpie", "builtin:codex", tutorial(lang).id], key: ["builtin:magpie", "builtin:codex"] },
  limits: { title: 60, summary: 200, body: 60000, tutorials: 50, selected: 10, image_bytes: 3 << 20 },
});

/** 认得的接口给出答案，其余返回 undefined 交给通用那份。 */
export function answer(path: string, write: boolean, body: string | null, lang: string): unknown {
  if (path === "/config") {
    return {
      ...X.config,
      capabilities: {
        ...X.config.capabilities,
        "portal-features": true,
        "portal-access": true,
        "portal-subjects": true,
        "portal-appearance": true,
        "portal-keys": true,
        announcements: true,
        tutorials: true,
        registration: true,
      },
    };
  }
  if (path === "/portal-access") return portalAccess();
  if (path === "/portal-appearance") {
    const change = JSON.parse(body ?? "{}");
    return { ...LOOK, ...change, key: { ...LOOK.key, ...change.key } };
  }
  if (path === "/announcements") return announcements();
  if (path === "/announcements/audience") return recipients();
  if (path === "/tutorials") return write ? { ...tutorial(lang), ...JSON.parse(body ?? "{}"), id: "t-new", version: 1 } : tutorialLibrary(lang);
  if (path === "/tutorials/selection") return { ...tutorialLibrary(lang).selection, ...JSON.parse(body ?? "{}") };
  if (/^\/tutorials\/[^/]+$/.test(path)) return { ...tutorial(lang), ...JSON.parse(body ?? "{}"), version: 4 };
  if (path === "/tenants") {
    if (!write) return { items: tenants() };
    return { ...X.tenants[1]!, id: "t-new", initial_password: "Sample-Password-1" };
  }
  if (path === "/content-moderation/word-policies/portal") {
    return { default_allowed: true, users: [] };
  }
  if (path === "/quota-resets") {
    return {
      provider: "codex",
      accounts: 3,
      reading: true,
      waves: [{ started_at: iso(-1.1 * DAY), accounts: 3, total: 3 }],
      news: { checked_at: iso(-10 * 60e3) },
    };
  }
  if (path === "/api-key-permission-profiles") {
    const items = X.profiles.map((profile) => ({
      ...profile,
      "portal-features": EXCEPTIONS[profile.id] ?? {},
      pricing: PRICING[profile.id] ?? {},
    }));
    return {
      items,
      "api-key-permission-profiles": items,
      "portal-features": switches(),
      capabilities: { ...X.accessCaps, ...features },
    };
  }
  if (path === "/end-users") {
    if (write) return created(lang);
    const items = X.endUsers.map((user) => ({ ...user, "profile-pricing": PRICING[user["permission-profile-id"]] ?? {} }));
    return { items, capabilities: { ...X.accessCaps, ...features } };
  }
  if (/^\/end-users\/[^/]+\/portal-access$/.test(path)) return userAccess();
  if (/^\/api-key-entries\/[^/]+\/portal-access$/.test(path)) return keyAccess();
  const grant = /^\/(end-users|api-key-entries)\/([^/]+)\/quota-grants$/.exec(path);
  if (grant) return standing(grant[1]!, grant[2]!);
  const owner = /^\/end-users\/([^/]+)\/api-keys$/.exec(path)?.[1];
  if (owner) return { items: userKeys(owner), capabilities: { ...X.accessCaps, ...features } };
  if (path === "/api-key-entries") {
    return {
      "api-key-entries": X.endUsers.slice(0, 6).map((user, i) => ({
        id: `k${i}`,
        key: `sk-sample-${i}`,
        name: `${user.display_name} · Laptop`,
        end_user_id: user.id,
      })),
    };
  }
  if (path === "/roles" && write) {
    const { name = "", description = "" } = JSON.parse(body ?? "{}");
    const copy = role("r9", "custom", granted(3));
    return { ...copy, name, description, system_protected: false };
  }
  if (path === "/routing-simulation") return simulation();
  if (path === "/model-openrouter-sync") {
    return {
      enabled: true,
      interval_minutes: 1440,
      last_sync_at: iso(-5 * H),
      last_seen: 814,
      last_added: 3,
      last_updated: 41,
      last_skipped: 0,
      price_refresh: { enabled: true, interval_minutes: 30, checked_at: iso(-12 * 60e3), error: "", changes: [] },
    };
  }
  return undefined;
}
