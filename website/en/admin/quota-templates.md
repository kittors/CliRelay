# Quota templates

A quota template says how much somebody may use and what they may use it for. Pick one when you create a user and you are done; change it later and everybody on it follows.

> It has nothing to do with [admin roles](/en/admin/roles). A role is about the panel, a template about the gateway.

## Create one

Portal & Users → Quota Templates → New template. Only the name is required. Anything left empty is unlimited.

### How much

| Setting | Meaning |
| --- | --- |
| Period quotas | Limits per 5 hours, day, week, month and in total, by cost, requests or tokens |
| Rules per model | A separate limit for one model or a group of them, such as $5 a day for the expensive ones |
| Concurrency | How many requests may run at once |
| RPM, TPM | Requests and tokens per minute |

With several limits, the first one reached stops the request.

### What for

The channel groups, channels and models that may be used. Nothing selected means no restriction.

### System prompt

Added to every request of everybody on the template.

### Portal features

Follow the portal settings is the default: the same as everybody. When people on this template should differ, choose Set for this template and decide what they get and what they do not; whatever you leave alone keeps following the [portal settings](/en/admin/portal-settings).

A copy of the template has them too, and deleting the template removes them.

## When quotas come back

| Period | Resets |
| --- | --- |
| 5 hours | five hours after the first request |
| Day | at midnight |
| Week | on Monday at midnight |
| Month | on the 1st at midnight |
| Total | never by itself |

Midnight follows `timezone` in `config.yaml`. Empty uses the server's time zone, which is UTC on many servers and in many containers.

## Template, account and key

```text
quota of the portal user (from the template, or set by hand)
   └─ shared by all their keys
        └─ a single key can have a smaller limit of its own
```

- With a template, the quota comes from it and is read-only on the user.
- The one exception is the lifetime spending limit, which is always set on the user.
- A key's limit cannot exceed the account's. When you lower a template, key limits above it are lowered too, and you are told how many.

## Deleting a template

People on it keep their current limits and access as settings of their own. Nobody becomes unlimited. The portal features are not kept: those follow the portal settings again.

## What people see at the limit

HTTP 429 with a message that names the limit, what was used and how much is allowed, plus a `Retry-After` header. See [Error codes](/en/help/errors).
