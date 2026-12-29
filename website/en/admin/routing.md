# Channel groups and scheduling

With several accounts connected, the gateway has to pick one for every request. This page explains how it picks, and how to keep some people on some accounts.

<Flow name="route" />

- A **channel** is one AI account or one upstream key.
- A **channel group** puts several together, and a request is served by one of them.

With one or two accounts you can skip this page; the default group is enough.

## When you need a group

- Some people should only use some accounts: create a group and tick only that group in their [quota template](/en/admin/quota-templates).
- One tool should only use some accounts: give the group a **path** and put it into the tool's address.

With the path `/coding`, the address is `https://relay.example.com/coding/v1`.

<Shot name="groups" alt="The Channel Groups page: pool capacity at the top, groups below">

1. **New group**.
2. **Simulate a request**: see where it would go without sending it.
3. **Scheduling**: how this group picks an account.
4. **Path**: put it into a tool's address, and the tool stays in this group.
5. **Pool capacity**: what all accounts of a vendor have left together, and whether it lasts until the reset.

</Shot>

Open a group:

<Shot name="group-edit" alt="The Edit group dialog">

1. **Path**: starts with `/`. Keep it short.
2. **Distribution**: see the table below. If you are not sure, leave the default.
3. **Session stickiness**: best left on; it is explained below.

</Shot>

## How requests are spread

| Distribution | Good for |
| --- | --- |
| Weighted share | The default. An empty weight is 1, and 0 takes the channel out |
| Least loaded first | Several similar accounts to even out |
| Fill one before the next | Using up one account first |
| By reset time | Spending first what renews first, so that nothing expires |

**Session stickiness** comes on top: one conversation stays on one account where possible, which hits the upstream's cache and is cheaper and faster. New conversations are spread as above.

## Limiting models

A group can allow a list of models or exclude some. Exclusions take `*`, for example `grok-imagine-*`. If it follows the upstream, new models work as soon as they appear.

## When an account fails

A failing channel rests for a while and the request goes to the next one. People usually do not notice.

- Whether 429 and 5xx cause a rest can be set per account, per channel and globally.
- 401, 403, 404 and a reset time the upstream announces always count.

When every channel is resting, requests get 429 `model_cooldown` with a `Retry-After` header.

## Virtual models

One name for the client, several real models behind it, in order or by weight. If a member has no account available or its upstream fails, the next one takes over before the client has received anything.

## Why did it go there

When somebody says it does not work, come here first; it is faster than reading logs. Press Simulate a request at the top right of Channel Groups:

<Shot name="simulation" alt="The result of a simulated request">

1. **Whose key**: the person who got the error.
2. **Which model** they asked for.
3. **The result**: green means it works, and names the account that serves it. Otherwise it says where it stopped.
4. **Every check on the way**: fix the one that did not pass.
5. **Why this account was not chosen**: it was just rate limited, for example, and rests a while longer.

</Shot>

Nothing is sent and nothing is spent.

::: info Editing routing in config.yaml does nothing
Routing, proxies, API keys and quota templates live in the database. The first start imports them from `config.yaml` and removes them from the file. After that, use the panel.
:::
