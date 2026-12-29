// @ts-nocheck 额度用量页的假数据：形状照后端，数字是编的。
import { BASE_TIME } from "./base.ts";
const DAY = 864e5, pad = (n) => String(n).padStart(2, "0");
const key = (d) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
const rnd = (s) => () => ((s = (s * 16807) % 2147483647) / 2147483647);
export function make(days, { tracked = 200, users = 47, now = BASE_TIME, many = 0, overview = false, account = "" } = {}) {
  const r = rnd(77), today = new Date(now); today.setHours(0, 0, 0, 0);
  const D = Array.from({ length: days }, (_, i) => key(new Date(today.getTime() - (days - 1 - i) * DAY)));
  const start = (k) => new Date(`${k}T00:00:00`).getTime(), W = 7 * DAY;
  const load = Array.from({ length: 100 }, (_, i) => { const g = new Date(today.getTime() - i * DAY).getDay(); return (g === 0 || g === 6 ? 0.35 : 1) * (0.6 + r() * 0.8); });
  const loadAt = (k) => load[Math.round((today.getTime() - start(k)) / DAY)] * (k === D.at(-1) ? 0.6 : 1);
  const defs = [
    ["codex:a", "design-team@example.com", "codex", "pro", 3.1, 21, 1.15, [["code_week", "m_quota.code_weekly", 1]]],
    ["codex:b", "ops@example.com", "codex", "pro", 5.4, 18, 0.8, [["code_week", "m_quota.code_weekly", 1], ["additional:codex_bengalfox:week", "GPT-5.3-Codex-Spark: Weekly", 0.3]]],
    ["codex:c", "research.long.mailbox.name@example-company.com", "codex", "team", 1.2, 16, 0.55, [["code_week", "m_quota.code_weekly", 1]]],
    ["antigravity:a", "lab@example.com", "antigravity", "pro", 2.3, 6, 0.7, [["antigravity:gemini_weekly", "Gemini Models", 1], ["antigravity:3p_weekly", "Claude and GPT models", 0.6]]],
    ["claude:a", "writer@example.com", "claude", "max", 4.2, 14, 0.9, [["seven_day", "", 1], ["five_hour", "", 0]]],
    ["xai:a", "grok@example.com", "xai", undefined, 6.0, 3, 0.25, [["weekly_limit", "", 1]]],
    ["codex:d", "backup@example.com", "codex", "plus", 0.5, 0, 0, [["code_week", "m_quota.code_weekly", 1]], true],
  ];
  const P = [["codex", "pro", "code_week", "m_quota.code_weekly"], ["codex", "plus", "code_week", "m_quota.code_weekly"], ["codex", "team", "code_week", "m_quota.code_weekly"], ["claude", "max", "seven_day", ""], ["xai", undefined, "weekly_limit", ""], ["antigravity", "ultra", "antigravity:gemini_weekly", "Gemini Models"]];
  for (let i = 0; i < many; i++) { const [pv, plan, wk, label] = P[i % P.length]; defs.push([`${pv}:m${i}`, `pool-${String(i + 1).padStart(3, "0")}@example.com`, pv, plan, 0.3 + (i * 0.37) % 6.5, 4 + i % 17, i % 23 === 0 ? 0 : 0.2 + (i % 11) * 0.12, [[wk, label, 1]], i % 41 === 0]); }
  let accounts = defs.map(([subject, name, provider, plan, phase, rich, heat, wins, disabled]) => {
    const per = D.map((k) => { const l = loadAt(k) * heat, req = Math.round(l * 900 * (0.8 + r() * 0.4)); return { requests: req, failures: Math.round(req * 0.02 * r()), tokens: Math.round(req * 61000), cost: +(l * rich * 6 * (0.9 + r() * 0.2)).toFixed(2) }; });
    const at = (k) => per[D.indexOf(k)];
    const windows = wins.map(([wk, label, share]) => {
      if (!share) { const periods = []; for (let s = now - 3 * DAY; s < now; s += 5.6 * 36e5) { const run = s + 18e6 > now; periods.push({ started_at: new Date(s).toISOString(), due_at: new Date(s + 18e6).toISOString(), ...(run ? {} : { ended_at: new Date(s + 18e6).toISOString() }), used_percent: Math.round(r() * 80), usage: { requests: 120, failures: 1, tokens: 7e6, cost: 9.4 } }); } return { key: wk, label, window_seconds: 18000, used: D.map(() => null), periods }; }
      const used = D.map((k, i) => (i < days - tracked ? null : Math.min(60, Math.round(loadAt(k) * heat * share * 21))));
      const periods = []; let end = now + phase * DAY;
      const spans = []; while (end - W > start(D[0]) - W) { spans.unshift([end - W, end, end]); end -= W; if (subject === "codex:a" && spans.length === 1) { spans[0][0] = spans[0][0]; end -= 0; } }
      if (subject === "codex:b" && spans.length > 1) { const p = spans.at(-2); p[2] = p[1] - 2.2 * DAY; spans.at(-1)[0] = p[2]; spans.at(-1)[1] = p[2] + W; spans.at(-1)[2] = p[2] + W; }
      for (const [s, due, e] of spans) { const run = e > now; const byDay = {}; let tot = 0; const u = { requests: 0, failures: 0, tokens: 0, cost: 0 };
        for (const k of D) { const a = start(k), b = a + DAY, o = Math.max(0, Math.min(b, e, now) - Math.max(a, s)) / (Math.min(b, now) - a); if (o <= 0) continue; const v = used[D.indexOf(k)]; if (v !== null) { const add = Math.min(100 - tot, v * o); byDay[k] = +add.toFixed(1); tot += add; } const x = at(k); u.requests += Math.round(x.requests * o * share); u.failures += Math.round(x.failures * o * share); u.tokens += Math.round(x.tokens * o * share); u.cost += x.cost * o * share; }
        const known = Object.keys(byDay).length > 0;
        periods.push({ started_at: new Date(s).toISOString(), due_at: new Date(due).toISOString(), ...(run ? {} : { ended_at: new Date(e).toISOString() }), ...(e < due ? { early: true } : {}), ...(known ? { used_percent: Math.round(tot), used_by_day: byDay } : {}), usage: { ...u, cost: +u.cost.toFixed(2) } }); }
      return { key: wk, label, window_seconds: 604800, used, periods };
    });
    return { subject, name, provider, plan, ...(disabled ? { disabled: true } : {}), daily: { requests: per.map((x) => x.requests), failures: per.map((x) => x.failures), tokens: per.map((x) => x.tokens), cost: per.map((x) => x.cost) }, windows };
  });
  const N = ["林一", "周舟", "陈予安", "Alice Baker", "吴桐", "许知远", "Dmitri", "数据分析机器人", "苏晚", "Kenji", "测试流水线", "何田", "Marta"];
  const consumers = Array.from({ length: users }, (_, i) => ({ key: i % 6 === 5 ? `key:k${i}` : `eu:u${i}`, label: i < N.length ? N[i] : `用户 ${i + 1}`, kind: i % 6 === 5 ? "key" : "user", hint: `u${i}` }));
  const everyone = accounts;
  if (account) accounts = accounts.filter((a) => a.subject === account);
  if (overview) accounts = accounts.map((a) => ({ ...a, windows: a.windows.map((q) => (q.window_seconds < 86400 ? { ...q, periods: [] } : q)) }));
  const rows = []; const w = consumers.map((_, i) => 1 / (1 + i) ** 1.1);
  D.forEach((day, di) => everyone.forEach((a) => { const pick = consumers.map((_, i) => (r() < (many ? 6 / users : 0.55) ? w[i] * (0.4 + r()) : 0)); const s = pick.reduce((x, y) => x + y, 0) || 1;
    pick.forEach((p, i) => { if (!p) return; const f = p / s; const q = Math.round(a.daily.requests[di] * f); if (q) rows.push({ day, consumer: consumers[i].key, account: a.subject, requests: q, failures: 0, tokens: Math.round(a.daily.tokens[di] * f), cost: a.daily.cost[di] * f }); }); }));
  D.forEach((day) => { rows.push({ day, consumer: "eu:u0", requests: 80, failures: 2, tokens: 9e5, cost: 1.8 }); rows.push({ day, account: "codex:a", requests: 9, failures: 0, tokens: 2e5, cost: 0.6 }); });
  return { board: { generated_at: new Date(now).toISOString(), days: D, tracked_since: D[Math.max(0, days - tracked)], accounts }, consumers: { generated_at: new Date(now).toISOString(), days: D, consumers, rows } };
}
