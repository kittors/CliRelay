// 拍图用的假数据：自助注册。形状照 /registration 和 /v0/portal/registration。
import { BASE_TIME } from "./base.ts";

const HOUR = 3600e3;
const DAY = 24 * HOUR;
const at = (ms: number) => new Date(BASE_TIME + ms).toISOString();

const mail = {
  provider: "smtp",
  from_address: "noreply@example.com",
  from_name: "Example Relay",
  smtp_host: "smtp.resend.com",
  smtp_port: 465,
  smtp_security: "tls",
  smtp_username: "resend",
  smtp_password: "********",
  cloudflare_account_id: "",
  cloudflare_api_token: "",
  configured: true,
  ready: true,
  tested_at: at(-20 * HOUR),
  last_error: "",
};

const overview = {
  settings: {
    enabled: true,
    email_verification: true,
    invite_codes: true,
    invite_required: false,
    user_invites: true,
    invite_template: "spend_first",
    email_domain_mode: "any",
    email_domains: [],
    permission_profile_id: "p3",
    initial_credit_usd: 5,
    plan_ids: [],
    daily_limit: 100,
  },
  open: true,
  missing: [],
  reward_applies: true,
  mail,
  stats: { today: 6, total: 148, with_invite: 61, reward_usd: 540, credit_usd: 740, active_invites: 3 },
  tenant_slug: "acme",
  tenant_name: "Acme Labs",
};

// ── 邀请规则 ──
const usd = (value: number) => ({ name: "usd", kind: "usd", min: 0.01, max: 100000, default: value });
const rule = (to: "inviter" | "invitee", when: string, amount: number, spend?: number) => ({
  to,
  when,
  when_params: spend === undefined ? {} : { usd: spend },
  give: "credit",
  give_params: { usd: amount },
});
const terms = (...rules: ReturnType<typeof rule>[]) => ({ rules, max_people: 0, max_usd: 0 });
const template = (id: string, value: ReturnType<typeof terms>) => ({ id, name: "", builtin: true, modified: false, terms: value });
const spendFirst = terms(rule("invitee", "signup", 5), rule("inviter", "spend", 5, 1));
const rulebook = {
  triggers: [
    { id: "signup", fields: [], ready: true, needs: "" },
    { id: "spend", fields: [usd(1)], ready: true, needs: "" },
    { id: "paid", fields: [], ready: true, needs: "payments" },
  ],
  rewards: [{ id: "credit", fields: [usd(5)], ready: true, needs: "" }],
  templates: [
    template("spend_first", spendFirst),
    template("both", terms(rule("invitee", "signup", 5), rule("inviter", "signup", 5))),
    template("newcomer", terms(rule("invitee", "signup", 5))),
    template("paid", terms(rule("invitee", "signup", 5), rule("inviter", "paid", 5))),
    template("record", terms()),
  ],
  selected: "spend_first",
};

const invite = (id: number, code: string, note: string, reward: number, max: number, used: number, expires: number | null, status = "active") => ({
  id: `inv-${id}`,
  code,
  note,
  terms: reward ? terms(rule("invitee", "signup", reward)) : terms(),
  owner: null,
  max_uses: max,
  used_count: used,
  ...(expires === null ? {} : { expires_at: at(expires * DAY) }),
  enabled: status !== "disabled",
  status,
  created_by: "maya",
  created_at: at(-id * 6.3 * DAY),
  updated_at: at(-id * 6.3 * DAY),
});
const invites = [
  invite(1, "FRIENDS", "Group chat", 10, 0, 38, null),
  invite(2, "K7QM-4XRA", "For Alice", 20, 1, 0, 24),
  invite(3, "MEETUP27", "Handed out at the meetup", 5, 50, 21, 9),
  invite(4, "9TWD-HB3E", "For Ben", 20, 1, 1, 11, "used_up"),
  invite(5, "WINTER", "Last winter's event", 5, 100, 64, -12, "expired"),
];

const reward = (id: string, value: ReturnType<typeof rule>, hours: number, have?: number) => ({
  id,
  rule: value,
  status: have === undefined ? "granted" : "pending",
  reason: "",
  amount_usd: value.give_params.usd,
  created_at: at(-hours * HOUR),
  ...(have === undefined ? { settled_at: at(-hours * HOUR) } : { progress: { have, need: value.when_params.usd ?? 1 } }),
});

const record = (id: number, email: string, code: number | null, hours: number, state = "active") => ({
  id: `rec-${id}`,
  end_user_id: `su-${id}`,
  email,
  email_verified: true,
  invite_code_id: code === null ? "" : invites[code]!.id,
  invite_code: code === null ? "" : invites[code]!.code,
  initial_credit_usd: 5,
  inviter: null,
  rewards: code === null ? [] : invites[code]!.terms.rules.map((value, index) => reward(`rw-${id}-${index}`, value, hours)),
  created_at: at(-hours * HOUR),
  account_status: state,
});
const records = [
  record(1, "nora.w@example.com", 0, 0.4),
  record(2, "sam@example.org", null, 1.7),
  record(3, "liwen@example.net", 2, 3.2),
  record(4, "dev.kato@example.com", 0, 6.1),
  record(5, "promo-77@example.org", null, 21, "disabled"),
  record(6, "marta.k@example.net", 3, 29),
];

/** 后台「注册与邀请」那一页。 */
export function adminRegistration(path: string, write: boolean, body: string | null): unknown {
  if (path === "/registration" || path.startsWith("/registration/settings")) return overview;
  if (path.startsWith("/registration/invite-rules")) return rulebook;
  if (path === "/registration/invite-codes") {
    if (!write) return { items: invites, total: invites.length };
    const draft = JSON.parse(body ?? "{}");
    return { items: [{ ...invite(6, draft.code || "P3VN-8KCD", draft.note ?? "", draft.terms?.rules[0]?.give_params.usd ?? 0, draft.max_uses ?? 0, 0, 30) }] };
  }
  if (path === "/registration/records") return { items: records, total: 148 };
  return undefined;
}

/** 用户自己在门户里看到的邀请页。 */
const friend = (id: number, email: string, days: number, have?: number) => ({
  id: `fr-${id}`,
  email,
  joined_at: at(-days * DAY),
  rewards: [reward(`fr-${id}`, spendFirst.rules[1]!, days * 24, have)],
});
export const portalInvites = {
  code: "QX7M-9KPA",
  tenant_slug: "acme",
  enabled: true,
  terms: spendFirst,
  reward_applies: true,
  summary: { people: 4, earned_usd: 10, pending_usd: 10 },
  people: [
    friend(1, "z***@example.com", 0.2, 0),
    friend(2, "m***@example.org", 1.4, 0.62),
    friend(3, "l***@example.net", 6),
    friend(4, "s***@example.com", 11),
  ],
  total: 4,
};

/** 门户上的注册。邀请码只认 FRIENDS。 */
export function portalRegistration(path: string, body: { invite_code?: string }): unknown {
  if (path === "/v0/portal/registration") {
    return { open: true, tenant_name: "Acme Labs", email_verification: true, invite_codes: true, invite_required: false, email_domains: [], initial_credit_usd: 5 };
  }
  if (path === "/v0/portal/registration/code") return { resend_after_seconds: 60, expires_in_seconds: 600 };
  if (path === "/v0/portal/registration/code/verify") return { ticket: "sample", expires_in_seconds: 1800 };
  if (path === "/v0/portal/registration/invite") {
    return body.invite_code === "FRIENDS" ? { reward_usd: 10, rules: [rule("invitee", "signup", 10)] } : { status: 404, body: { error: { code: "invite_invalid", message: "" } } };
  }
  return undefined;
}
