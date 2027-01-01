/**
 * 拍图用的假后端：面板发出的请求全在浏览器里拦下来，用示例数据回答，不连任何真实服务。
 * 没认出来的接口回一份空列表，并记进 unknown，跑完会列出来。
 */
import { existsSync, statSync } from "node:fs";
import type { Page } from "playwright-core";
import { make as makeBoard } from "./data/board.ts";
import { localize, type Lang } from "./data/zh.ts";
import * as X from "./data/panel.ts";
import * as D from "./data/docs.ts";
import { install as installPortal, portalExtra } from "./data/portal.ts";
import { adminRegistration, portalInvites, portalRegistration } from "./data/registration.ts";

export type Mode = "admin" | "portal" | "key" | "signed-out";
export const ORIGIN = "https://relay.example.com";
export const unknown = new Set<string>();

const PANEL = process.env.PANEL_DIST;
if (!PANEL || !existsSync(`${PANEL}/manage.html`)) {
  throw new Error("先设 PANEL_DIST，指向解压后的 panel-dist.zip（codeProxy 的发布附件）");
}

const file = (path: string) => {
  const at = `${PANEL}/${path.replace(/^\/manage\/?/, "")}`;
  return existsSync(at) && statSync(at).isFile() ? at : `${PANEL}/manage.html`;
};

const board = (days: number) => {
  const names = [...X.people.map(([, name]) => name), "Nightly tests"];
  const made = makeBoard(days);
  made.consumers.consumers.forEach((item: { label: string }, i: number) => {
    item.label = names[i] ?? `Member ${i + 1}`;
  });
  return made;
};

export async function install(page: Page, mode: Mode, lang: Lang, options: Record<string, unknown>) {
  const t = <T>(value: T): T => localize(value, lang);
  await page.addInitScript(
    ([mode, lang, name]) => {
      const expiresAt = Date.now() + 864e5;
      const origin = "https://relay.example.com";
      if (mode === "admin") {
        localStorage.setItem(
          "code-proxy-admin-auth",
          JSON.stringify({ apiBase: origin, managementKey: "cps_sample", rememberPassword: true, expiresAt }),
        );
      }
      if (mode === "portal") {
        localStorage.setItem(
          "code-proxy-portal-auth",
          JSON.stringify({
            apiBase: origin,
            accessToken: "cpt_sample",
            refreshToken: "cpr_sample",
            remember: true,
            expiresAt,
            user: { id: "u-alice", username: "alice", display_name: name },
          }),
        );
      }
      if (mode === "key") {
        localStorage.setItem(
          "apiKeyUsage.lastApiKey.v1",
          JSON.stringify({ apiKey: `sk-9fK2${"X".repeat(16)}a81f`, name: "MacBook" }),
        );
      }
      localStorage.setItem("cli-proxy-language", JSON.stringify(lang));
      localStorage.setItem("code-proxy-admin-theme", "light");
      localStorage.setItem("authFilesPage.quotaAutoRefreshMs.v1", "0");
    },
    [mode, lang === "zh" ? "zh-CN" : "en", t("Alice Chen")] as const,
  );
  await page.routeWebSocket("**/v0/management/system-stats/ws**", (ws) => {
    ws.onMessage(() => ws.send(JSON.stringify(X.systemStats)));
    ws.send(JSON.stringify(X.systemStats));
  });
  await page.route(`${ORIGIN}/**`, (route) =>
    route.fulfill({ path: file(new URL(route.request().url()).pathname) }),
  );

  if (mode === "portal" || mode === "key" || options.portal) {
    const portal = portalExtra({ all: true, expiry: 12, ...options });
    // 只拿着一把 Key 的人：没有账号的那些接口，模型照样能查。
    const extra: typeof portal =
      mode === "key" ? (path, ...rest) => (path === "/v1/models" || path.endsWith("/public/tutorials") ? portal(path, ...rest) : undefined) : portal;
    const signup: typeof portal = (path, method, body, ...rest) =>
      (options.signup ? portalRegistration(path, body) : undefined) ??
      (options.invites && path === "/v0/portal/invites" ? portalInvites : undefined) ??
      extra(path, method, body, ...rest);
    await installPortal(page, { ...options, extra: signup, localize: t });
    return;
  }

  await page.route("**/v0/**", (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const query = url.searchParams;
    const path = url.pathname.replace(/^\/v0(\/management)?/, "");
    const write = request.method() !== "GET";
    const days = (fallback: number) => Number(query.get("days") ?? fallback);
    const json = (body: unknown, status = 200) =>
      route.fulfill({
        status,
        json: t(body),
        headers: { "x-cpa-version": D.VERSION, "x-cpa-build-date": "2026-12-28T06:10:00Z" },
      });

    const special = adminRegistration(path, write, request.postData()) ?? D.answer(path, write, request.postData(), lang);
    if (special !== undefined) return json(special);

    const fixed: Record<string, () => unknown> = {
      "/auth/me": () => ({ principal: X.principal }),
      "/update/check": () => D.update(options.update === true, lang),
      "/update/progress": () => ({ status: "idle", stage: "idle", logs: [] }),
      "/system-stats": () => X.systemStats,
      "/dashboard-summary": () => X.dashboard(days(7)),
      "/ai-accounts/usage-board": () => board(days(14)).board,
      "/ai-accounts/pool-capacity": () => X.poolCapacity,
      "/usage/daily-consumers": () => board(days(14)).consumers,
      "/end-users/access-freezes": () => ({ items: [], total: 0 }),
      "/update/events": () => ({ items: [] }),
      "/loop-guard": () => ({ enabled: false, settings: {}, items: [] }),
      "/auth-group-model-owner-mappings": () => ({ items: [] }),
      "/cluster": () => X.cluster(),
      "/usage/monitor/overview": () => X.monitorOverview(query.get("range") ?? "24h"),
      "/usage/monitor/realtime": () => X.realtime,
      "/usage/monitor/in-flight": () => X.inFlight,
      "/usage/logs": () => D.logs(),
      "/usage/entity-stats": () => X.entityStats,
      "/usage/auth-file-trend": () => ({ points: [] }),
      "/request-log-storage/store-content": () => ({ enabled: false }),
      "/privacy-masking/summary": () => X.maskSummary(days(7)),
      "/privacy-masking/records": () => X.maskRecords,
      "/privacy-masking/settings": () => X.maskSettings,
      "/auth-files": () => ({ files: X.authFiles.map((item) => item.file) }),
      "/ai-accounts/status": () => ({ items: X.authFiles.map((item) => item.status) }),
      "/content-moderation/profiles": () => X.moderation,
      "/content-moderation/word-policies": () => X.wordPolicies,
      "/models/configured-availability": () => ({ scoped: true, data: X.models }),
      "/models": () => ({ data: X.models }),
      "/model-path-availability": () => X.pathAvail,
      "/model-configs": () => ({ data: X.models, items: X.models }),
      "/model-owner-presets": () => ({ data: X.owners, items: X.owners }),
      "/routing-config/virtual-models": () => ({ items: X.routing["virtual-models"] }),
      "/routing-config": () => X.routing,
      "/channel-groups": () => ({ items: X.groups }),
      "/proxy-pool": () => X.proxyPool,
      "/proxy-pool/egress-status": () => ({
        enabled: true,
        items: X.proxyPool.items.map((item) => ({
          proxy_id: item.id,
          state: "closed",
          healthy: true,
          latency_ms: X.proxyLatency[item.id],
        })),
      }),
      "/alerts/settings": () => ({ ...X.alertSettings, language: lang === "zh" ? "zh-CN" : "en" }),
      "/tenants": () => ({ items: X.tenants }),
      "/users": () => ({ items: D.users }),
      "/roles": () => ({ items: D.roles }),
      "/permissions": () => ({ items: X.permissions }),
      "/menus": () => ({ items: X.menus }),
      "/audit-logs": () => X.auditLogs,
      "/proxy-url": () => ({ "proxy-url": "" }),
      "/codex-oauth-admission": () => ({ allowed_clients: [], available_allowed_clients: [] }),
    };
    const known = fixed[path];
    if (known) return json(known());
    if (path.startsWith("/ai-accounts/status-refresh")) {
      const total = X.authFiles.length;
      return json({ job_id: "job-1", state: "completed", total, completed: total, failed: 0, results: [] });
    }
    if (path.startsWith("/alerts/events")) return json(X.alertEvents);
    if (path.startsWith("/proxy-pool/")) {
      return json({ ok: true, statusCode: 204, status_code: 204, latencyMs: 86, latency_ms: 86, message: "" });
    }
    const kind = path.slice(1);
    if (kind in X.providers) return json({ [kind]: X.providers[kind], capabilities: {} });
    if (path === "/config.yaml") {
      return route.fulfill({ contentType: "text/yaml; charset=utf-8", body: X.configYaml });
    }

    unknown.add(`${request.method()} ${path}`);
    return json({ items: [], files: [], points: [], data: [], results: [], total: 0, config: {} });
  });
}
