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
  tenant_slug: "",
  home: true,
  home_tenant: "",
};

const invite = (id: number, code: string, note: string, reward: number, max: number, used: number, expires: number | null, status = "active") => ({
  id: `inv-${id}`,
  code,
  note,
  reward_usd: reward,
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

const record = (id: number, email: string, code: number | null, hours: number, state = "active") => ({
  id: `rec-${id}`,
  end_user_id: `su-${id}`,
  email,
  email_verified: true,
  invite_code_id: code === null ? "" : invites[code]!.id,
  invite_code: code === null ? "" : invites[code]!.code,
  initial_credit_usd: 5,
  reward_usd: code === null ? 0 : invites[code]!.reward_usd,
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
  if (path === "/registration/invite-codes") {
    if (!write) return { items: invites, total: invites.length };
    const draft = JSON.parse(body ?? "{}");
    return { items: [{ ...invite(6, draft.code || "P3VN-8KCD", draft.note ?? "", draft.reward_usd ?? 0, draft.max_uses ?? 0, 0, 30) }] };
  }
  if (path === "/registration/records") return { items: records, total: 148 };
  return undefined;
}

/** 门户登录页上的注册。邀请码只认 FRIENDS。 */
export function portalRegistration(path: string, body: { invite_code?: string }): unknown {
  if (path === "/v0/portal/registration") {
    return { open: true, email_verification: true, invite_codes: true, invite_required: false, email_domains: [], initial_credit_usd: 5 };
  }
  if (path === "/v0/portal/registration/code") return { resend_after_seconds: 60, expires_in_seconds: 600 };
  if (path === "/v0/portal/registration/code/verify") return { ticket: "sample", expires_in_seconds: 1800 };
  if (path === "/v0/portal/registration/invite") {
    return body.invite_code === "FRIENDS" ? { reward_usd: 10 } : { status: 404, body: { error: { code: "invite_invalid", message: "" } } };
  }
  return undefined;
}
