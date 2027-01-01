# 错误码

报错时先分清是谁拦下来的，再往下找具体那一条。

<Flow name="blame" />

## 错误长什么样

错误的样子跟着你用的协议走。下面是 OpenAI 格式，要看的是 `code` 和 `message`：

```json
{
  "error": {
    "message": "Daily spending limit exceeded: $5.02 of $5.00 used today. …",
    "type": "rate_limit_exceeded",
    "code": "daily_spending_limit_exceeded"
  }
}
```

额度类的拒绝还带这些响应头，方便工具只显示状态码时排查：

| 响应头 | 内容 |
| --- | --- |
| `X-CliRelay-Quota-Code` | 和 `code` 一样 |
| `X-CliRelay-Quota-Limit`、`X-CliRelay-Quota-Current` | 上限、已用 |
| `X-CliRelay-Quota-Scope` | `account` 是账号的额度，`key` 是单把 Key 的 |
| `X-CliRelay-Quota-Period` | `5h`、`day`、`week`、`month`、`lifetime` |
| `Retry-After` | 多少秒后可以再试 |

## 自己的额度到了

| 状态 | code | 是什么 |
| --- | --- | --- |
| 429 | `concurrency_limit_exceeded` | 同时进行的请求太多 |
| 429 | `rpm_limit_exceeded` | 一分钟内请求太多 |
| 429 | `tpm_limit_exceeded` | 一分钟内 token 太多 |
| 429 | `daily_limit_exceeded` | 今天的请求次数用完 |
| 429 | `total_quota_exceeded` | 总请求次数用完，不会自动恢复 |
| 429 | `daily_spending_limit_exceeded` | 今天的费用用完 |
| 429 | `period_spending_limit_exceeded` | 5 小时、本周或本月的费用用完 |
| 429 | `spending_limit_exceeded` | 总费用用完，不会自动恢复 |
| 429 | `model_quota_exceeded` | 某个模型单独的上限到了 |
| 402 | `subscription_expired` | 套餐到期 |
| 503 | `quota_usage_unavailable` | 暂时读不到用量，为了不超额先拒绝，稍后再试 |

消息里写着 `still in flight` 时，是还没结束的请求先占着额度，等它们结束就会放出来。

## 不让用

| 状态 | code | 是什么 |
| --- | --- | --- |
| 401 | `Invalid API key`（在错误信息里） | Key 不对、已停用，或者主人被停用 |
| 403 | `model_not_allowed` | Key 或者额度模板没有放行这个模型 |
| 403 | `model_not_allowed_by_channel_group` | 渠道分组不提供这个模型 |
| 403 | `provider_access_frozen` | 对这一家上游的使用被冻结 |
| 404 | `model_not_found` | 这个模型被管理员停用了 |
| 400 | `unsupported_content` | 请求里带了这个模型收不了的内容，比如把录音发给只看文字和图片的模型。请求没有发往上游，换个能收的模型，或去掉它再试 |

## 上游没有能用的账号

除了第一行，看的是**错误信息里的字样**，`code` 可能只是笼统的 `internal_server_error`。

| 状态 | 错误信息里有 | 是什么 |
| --- | --- | --- |
| 429 | `model_cooldown` | 能提供这个模型的账号都在冷却，看 `Retry-After` |
| 500 | `auth_unavailable` | 有账号，但现在都不能用 |
| 500 | `auth_not_found` | 没有账号能接，多半是渠道分组没配对 |
| 500 | `auth_excluded_by_weight` | 分组里每个渠道的权重都是 0 |
| 502 | `unknown provider for model` | 没有任何上游提供这个模型，多半是模型名写错 |
| 503 | `egress_unavailable` | 这个账号走的代理坏了，看 `Retry-After` |

## 管理面板和门户

| 状态 | code | 是什么 |
| --- | --- | --- |
| 401 | `invalid_credentials` | 用户名或密码错误 |
| 401 | `account_disabled` | 账号被停用 |
| 401 | `session_expired`、`session_revoked` | 登录过期，或者密码被改过 |
| 403 | `permission_denied` | 角色没有这个权限 |
| 403 | `tenant_suspended`、`tenant_expired` | 租户被停用或到期 |
| 403 | `remote_management_disabled` | 用管理密钥从别的机器访问，但没有打开 `remote-management.allow-remote` |
| 409 | `version_conflict` | 你打开之后别人改过，刷新再改 |
| 409 | `protected_resource` | 受保护的项目，不能改或删，比如现成角色 |

## 自助注册

| 状态 | code | 是什么 |
| --- | --- | --- |
| 403 | `registration_closed` | 没带租户标识，租户没有开放注册，或者还差发信、限额没配好 |
| 403 | `registration_daily_limit` | 今天的注册名额用完了 |
| 400 | `email_domain_not_allowed` | 这种邮箱不收 |
| 409 | `email_taken` | 这个邮箱已经有账号，直接登录 |
| 400 | `email_code_wrong`、`email_code_expired`、`email_code_exhausted` | 验证码不对、过了 10 分钟、错了 5 次 |
| 429 | `email_code_wait`、`email_code_daily_limit` | 发得太密，或者这个邮箱今天发满 10 封 |
| 400 | `invite_required`、`invite_invalid`、`invite_disabled`、`invite_expired`、`invite_used_up` | 没填邀请码，或者邀请码用不了 |
| 409 | `invite_repeated` | 这个邮箱用过这个邀请码 |
| 403 | `invites_closed` | 管理员没开放注册，或者关了用户邀请 |
| 400 | `invite_reward_without_limit` | 新账号没有总额度上限，送额度没处加，先填自带额度 |
| 409 | `invite_personal` | 这是用户自己的邀请码，只能改备注、停用、启用 |
| 409 | `invite_rules_in_use` | 这套邀请规则正在用，换成别的再删 |
| 424 | `mail_send_failed` | 验证码没发出去，在「注册与邀请码」→「发信」里看原因 |

怎么配见[注册与邀请码](/admin/registration)。

表里没有的，一般是上游原样返回的错误，按上游的说明查。
