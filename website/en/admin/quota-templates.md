# Quota templates

A quota template is a plan you write down once: how much somebody may use, which models, and what the portal shows them. Pick one when you create a user and you are done. Change it later and **everybody on it changes**.

<Flow name="quota" />

> It has nothing to do with [admin roles](/en/admin/roles). A role is about the panel, a template about the gateway.

## Create one

<Shot name="templates" alt="The Quota Templates page, one card per template">

1. **New template**: only the name is required. Anything left empty is unlimited.
2. **How many accounts are on it**: look here before you change something.
3. **Edit it**: the pencil. Next to it are copy and delete.

</Shot>

## How much

Open a template and choose Quota on the left:

<Shot name="template-quota" alt="The quota of a template: one row per way of counting, one column per period">

1. **Every 5 hours**: 20 here means at most $20 every five hours.
2. **Every week**: you can set several periods. The first one reached stops the request.
3. **Empty means no limit.**
4. **How many people it reaches**: once you save, these accounts follow the new numbers.

</Shot>

The three rows count money, requests and tokens. Usually the first row is all you need.

The other entries on the left are there when you need them:

| Open | To set |
| --- | --- |
| Model rules | A separate limit for one expensive model, such as $5 a day |
| Access scope | Which channel groups, channels and models may be used. Nothing selected means no restriction |
| Rate limits & prompt | How many requests at once and per minute, and a text added to every request |

### Portal features

What people on this template see in the portal. By default the same as everybody. To make it differ, choose Set for this template:

<Shot name="template-features" alt="The portal features of a template, with the portal as people see it">

1. **Set for this template**: now the switches below belong to this template.
2. **One switch per feature**: whatever you leave alone keeps following the [portal settings](/en/admin/portal-settings).
3. **What they see**: the picture changes as you flip a switch. Dashed boxes are not shown.

</Shot>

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

## Template, account, key: which one counts

- With a template, the quota comes from it and is read-only on the user.
- The one exception is the lifetime spending limit, which is always set on the user.
- A key can only have less than its account. When you lower a template, key limits above it are lowered too, and you are told how many.

## Deleting a template

People on it keep their current limits and access as settings of their own. Nobody becomes unlimited. The portal features are not kept: those follow the portal settings again.

## What people see at the limit

Their tool reports HTTP 429 with a message that names the limit, what was used and how much is allowed, plus a `Retry-After` header with the seconds until it comes back. See [Error codes](/en/help/errors).
