# Channel groups and scheduling

A **channel** is one AI account or one upstream key. A **channel group** puts several together. It decides where a request may go, and how requests are spread.

With one or two channels you can skip this page; the default group is enough.

## When you need a group

- Some people should only use some accounts: create a group and tick only that group in their [quota template](/en/admin/quota-templates).
- One tool should only use some accounts: give the group a **path** and put it into the tool's address.

With the path `/coding`, the address is `https://relay.example.com/coding/v1`.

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

Channel Groups → Simulate a request: pick a key and a model, and the page lists every step, which channels were ruled out and why, and which one was chosen. Faster than reading logs.

::: info Editing routing in config.yaml does nothing
Routing, proxies, API keys and quota templates live in the database. The first start imports them from `config.yaml` and removes them from the file. After that, use the panel.
:::
