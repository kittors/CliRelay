# Error codes

First find out who refused, then look for the exact line below.

<Flow name="blame" />

## What an error looks like

Errors follow the protocol you use. This is the OpenAI form; look at `code` and `message`:

```json
{
  "error": {
    "message": "Daily spending limit exceeded: $5.02 of $5.00 used today. …",
    "type": "rate_limit_exceeded",
    "code": "daily_spending_limit_exceeded"
  }
}
```

Refusals over a quota also carry these headers, for tools that only show the status:

| Header | Contents |
| --- | --- |
| `X-CliRelay-Quota-Code` | same as `code` |
| `X-CliRelay-Quota-Limit`, `X-CliRelay-Quota-Current` | the limit and what was used |
| `X-CliRelay-Quota-Scope` | `account` for the quota of the account, `key` for that of one key |
| `X-CliRelay-Quota-Period` | `5h`, `day`, `week`, `month` or `lifetime` |
| `Retry-After` | seconds until it is worth trying again |

## Your own quota is used up

| Status | Code | Meaning |
| --- | --- | --- |
| 429 | `concurrency_limit_exceeded` | Too many requests at once |
| 429 | `rpm_limit_exceeded` | Too many requests in a minute |
| 429 | `tpm_limit_exceeded` | Too many tokens in a minute |
| 429 | `daily_limit_exceeded` | Today's requests are used up |
| 429 | `total_quota_exceeded` | All requests are used up; this does not reset |
| 429 | `daily_spending_limit_exceeded` | Today's spending limit is reached |
| 429 | `period_spending_limit_exceeded` | The limit for 5 hours, the week or the month is reached |
| 429 | `spending_limit_exceeded` | The lifetime limit is reached; this does not reset |
| 429 | `model_quota_exceeded` | The separate limit of a model is reached |
| 402 | `subscription_expired` | The plan has ended |
| 503 | `quota_usage_unavailable` | Usage cannot be read right now, so the request is refused rather than overspent. Try again shortly |

When a message says `still in flight`, running requests hold part of the quota and give back what they do not use.

## Not allowed

| Status | Code | Meaning |
| --- | --- | --- |
| 401 | `Invalid API key` (in the message) | The key is wrong or disabled, or its owner is disabled |
| 403 | `model_not_allowed` | The key or the quota template does not include the model |
| 403 | `model_not_allowed_by_channel_group` | The channel group does not serve the model |
| 403 | `provider_access_frozen` | Your use of this upstream has been stopped |
| 404 | `model_not_found` | An administrator switched the model off |
| 400 | `unsupported_content` | The request carries something the model cannot receive, such as a recording sent to a model that reads only text and images. It was not sent upstream: use a model that accepts it, or remove it |

## No upstream account available

Except for the first line, look for the words **in the message**; `code` may only say `internal_server_error`.

| Status | The message contains | Meaning |
| --- | --- | --- |
| 429 | `model_cooldown` | Every account that serves the model is resting; see `Retry-After` |
| 500 | `auth_unavailable` | There are accounts, but none can be used now |
| 500 | `auth_not_found` | No account can take it, usually a channel group that does not fit |
| 500 | `auth_excluded_by_weight` | Every channel in the group has weight 0 |
| 502 | `unknown provider for model` | No upstream offers the model, usually a misspelled name |
| 503 | `egress_unavailable` | The proxy this account goes through is broken; see `Retry-After` |

## Admin panel and portal

| Status | Code | Meaning |
| --- | --- | --- |
| 401 | `invalid_credentials` | Wrong username or password |
| 401 | `account_disabled` | The account is disabled |
| 401 | `session_expired`, `session_revoked` | The sign-in expired, or the password was changed |
| 403 | `permission_denied` | The role does not include this |
| 403 | `tenant_suspended`, `tenant_expired` | The tenant is suspended or expired |
| 403 | `remote_management_disabled` | The management key was used from another machine while `remote-management.allow-remote` is off |
| 409 | `version_conflict` | Somebody changed it after you opened it; reload and try again |
| 409 | `protected_resource` | It cannot be changed or deleted, like a ready-made role |

## Sign-up

| Status | Code | Meaning |
| --- | --- | --- |
| 403 | `registration_closed` | No tenant was named, its sign-up is off, or email or a limit still has to be set up |
| 403 | `registration_daily_limit` | Today's sign-ups are full |
| 400 | `email_domain_not_allowed` | This kind of email is not accepted |
| 409 | `email_taken` | The address already has an account; sign in |
| 400 | `email_code_wrong`, `email_code_expired`, `email_code_exhausted` | Wrong code, older than 10 minutes, or wrong 5 times |
| 429 | `email_code_wait`, `email_code_daily_limit` | Too soon after the last code, or 10 codes today already |
| 400 | `invite_required`, `invite_invalid`, `invite_disabled`, `invite_expired`, `invite_used_up` | No invite code, or one that does not work |
| 409 | `invite_repeated` | The address has used this code before |
| 403 | `invites_closed` | Sign-up is closed, or users may not invite others |
| 400 | `invite_reward_without_limit` | New accounts have no total budget to add credit to; set a starting credit first |
| 409 | `invite_personal` | A user's own code: only its note can change, and it can be turned off or on |
| 409 | `invite_rules_in_use` | This set of invite rules is in use; choose another before deleting it |
| 424 | `mail_send_failed` | The code could not be sent; the reason is under Sign-up & Invites → Email |

How to set it up: [Sign-up and invites](/en/admin/registration).

Anything else usually comes straight from the upstream; look it up in their documentation.
