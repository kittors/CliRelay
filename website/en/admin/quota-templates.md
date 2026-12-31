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

The last column, Total, is a **total allowance**: each user has one of their own, spent once, never refilled by itself. It counts everything spent so far, not what is left. To give one person more, fill in Total on their account; it is **added to** what the template gives. $100 from the template and $20 of their own make $120.

The other entries on the left are there when you need them:

| Open | To set |
| --- | --- |
| Model rules | A separate limit for one expensive model, such as $5 a day |
| Access scope | Which channel groups, channels and models may be used. Nothing selected means no restriction |
| Rate limits & prompt | How many requests at once and per minute, and a text added to every request |

### Billing rate

A request really cost $1. With a rate of 0.6, only $0.6 is taken off the person's quota, and $0.6 is what they see. Choose Billing rate on the left:

<Shot name="template-rate" alt="The billing rate of a template">

1. **All models**: 0.6 is a discount to 60%, 1.5 adds half, 0 charges nothing. Empty means 1, the real cost.
2. **Worked out for you**: what is taken off for a real cost of $1.
3. **Per model**: a different rate for some models. Choose all models of one maker, such as All Claude models, or a kind of model (models that read images, image, video or audio models), or write a pattern such as `claude-opus-*`.

</Shot>

When a model matches several of them, a rate that names it, patterns such as `claude-opus-*` included, comes before one for a maker or a kind. Between two of the same sort, the one higher up counts. So "all Claude models 0.8, Opus 1" works in any order.

#### By time: a different rate at different hours

Press By time next to a rate to make nights cheaper, days dearer or weekends a bargain:

<Shot name="template-rate-time" alt="A rate with two time windows, and a picture of the rate at every hour of the week">

1. **One window**: which days, from when to when, at which rate. It may cross midnight, such as 22:00 to 08:00.
2. **Another window**: windows cannot overlap.
3. **The week at a glance**: coloured hours use that window, the others use the usual rate.

</Shot>

Hours follow the time zone of the server, which is written below the windows. A request is charged at the rate of the moment it started, even if it runs into the next window. Each rate under Per model can have windows of its own.

Input, output and cached tokens are all included: the request is priced at the model's prices first, then multiplied by the rate.

A rate can be set in three places, and the one closest to the request counts: **the key → the user → the quota template**. Set nowhere, it is 1.

For one key: press the key icon in the user's row under Portal Users, Manage API Keys. The list has a Billing rate column with the rate each key is charged at now; click the figure to change it.

<Shot name="portal-user-keys" alt="The keys of one user, with a Billing rate column in the middle">

1. **Pale**: nothing set for this key, so it follows the user or the template.
2. **Tinted**: this key has a rate of its own.

</Shot>

Portal users can also set a rate on a key of their own, for example one they hand to somebody else. It counts from the list price as well and does not multiply with the three above. It only decides how fast that key's own limits are used up and what its holder sees; the user is still charged by the three places above. To keep it from them, turn off Set limits on their keys in [Portal settings](/en/admin/portal-settings).

| Who is looking | What they see |
| --- | --- |
| You: dashboard, monitoring, request logs, spending and totals of AI accounts | the **real cost**, whatever the rate |
| Portal users and people looking up a key | the amount after the rate, which is also what their quota is charged. Available models shows the rate each model is charged at now, and when it changes next. To keep that from them, turn the page off in [Portal settings](/en/admin/portal-settings) |

Open a request under Request Logs to see both: what it really cost, and how much was charged at which rate. Changing a rate affects later requests only.

### Portal features

What people on this template see in the portal. By default the same as everybody. To make it differ, choose Set for this template. For one person or one key, see [Only for some people](/en/admin/portal-settings#only-for-some-people).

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
- The one exception is Total in the Spending row: the user's own cell can always be filled in, and is added to the template's.
- A **billing rate** can be set on every level, see [above](#billing-rate). Somebody on a template can still have a rate of their own.
- The limits of a key can only be lower than those of its account. When you lower a template, key limits above it are lowered too, and you are told how many.

## Deleting a template

People on it keep their current limits and access as settings of their own. Nobody becomes unlimited. The portal features are not kept: those follow the portal settings again.

## What people see at the limit

Their tool reports HTTP 429 with a message that names the limit, what was used and how much is allowed, plus a `Retry-After` header with the seconds until it comes back. See [Error codes](/en/help/errors).
