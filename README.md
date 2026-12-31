<p align="center">
  <img src="docs/images/readme-showcase/logo.svg" width="96" height="96" alt="CliRelay logo">
</p>

<h1 align="center">CliRelay</h1>

<p align="center">
  <strong>A self-hosted gateway that puts your AI coding subscriptions and API keys behind one endpoint, with a multi-tenant control panel to run it.</strong>
</p>

<p align="center">
  Route Claude Code, Codex, Gemini CLI and any OpenAI-compatible client through the accounts you already pay for.<br/>
  See every request, cap every key, and fail over automatically when an account runs dry.
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.26+-00ADD8?style=for-the-badge&logo=go&logoColor=white" alt="Go">
  <img src="https://img.shields.io/badge/PostgreSQL-15+-4169E1?style=for-the-badge&logo=postgresql&logoColor=white" alt="PostgreSQL">
  <img src="https://img.shields.io/badge/License-MIT-22c55e?style=for-the-badge" alt="License">
  <img src="https://img.shields.io/github/stars/kittors/CliRelay?style=for-the-badge&color=f59e0b" alt="Stars">
  <img src="https://img.shields.io/github/v/release/kittors/CliRelay?style=for-the-badge&color=8b5cf6" alt="Release">
</p>

<p align="center">
  English | <a href="README_CN.md">中文</a>
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> ·
  <a href="https://kittors.github.io/CliRelay/en/">Docs</a> ·
  <a href="https://github.com/kittors/codeProxy">Control panel</a> ·
  <a href="https://github.com/kittors/CliRelay/releases">Releases</a> ·
  <a href="https://github.com/kittors/CliRelay/issues">Report a bug</a>
</p>

<p align="center">
  <img src="docs/images/readme-showcase/monitor-center.png" width="100%" alt="CliRelay monitor center: health score, live traffic and the requests in flight" />
</p>

---

## Contents

- [What is CliRelay?](#what-is-clirelay)
- [Highlights](#highlights)
- [How a request flows](#how-a-request-flows)
- [A tour of the control panel](#a-tour-of-the-control-panel)
- [A page for your users](#a-page-for-your-users)
- [Supported providers](#supported-providers)
- [Quick start](#quick-start)
- [Connect your tools](#connect-your-tools)
- [Configuration essentials](#configuration-essentials)
- [Deployment options](#deployment-options)
- [Architecture](#architecture)
- [Documentation](#documentation)
- [Contributing](#contributing)
- [License and acknowledgements](#license-and-acknowledgements)

## What is CliRelay?

> **A heavily extended fork of [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)**, rebuilt around a production management layer, a web control panel and day-2 operations.

CliRelay turns AI CLI subscriptions, OAuth credentials, provider API keys and OpenAI-compatible upstreams into **one managed API layer**. Clients talk to a single endpoint using the OpenAI, Anthropic or Gemini protocol; CliRelay authenticates them with its own client keys, picks a healthy upstream account, translates the request when needed, and records what happened.

It is built to be **run by a team**. Tenants keep their accounts, keys and data apart; admin members get roles with fine-grained permissions; every security-sensitive change lands in an audit log; and portal users get a page of their own, where they manage several API keys and see what is left without asking an admin.

PostgreSQL 15+ is the source of truth for runtime data. Redis 7+ holds caches, locks, rate limits, queues and other rebuildable state.

## Highlights

| | |
| :-- | :-- |
| 🔌 **One endpoint, every provider** | Claude, Codex, Gemini CLI, Antigravity, Vertex, Bedrock, xAI/Grok, Qwen, Kimi, iFlow, OpenCode Go, ClinePass, Ollama Cloud, Command Code and any OpenAI-compatible upstream behind `http://your-host:8317`, speaking OpenAI Chat / Responses, Anthropic Messages and Gemini, plus image and video generation. |
| 🧭 **Routing that survives bad days** | Channel groups and custom paths decide where traffic may go. Accounts are picked by weight, by load, one after another, or by whose quota renews first, with sessions pinned if you like. Cooldowns, failover and first-token timeouts move a request off a failing account; virtual models move it on to another model. |
| 📈 **See everything** | A monitor center with a health score, live traffic, the requests in flight, P50–P99 latency and time to first token, failure analysis and a portal user → model → channel traffic flow, how much quota each AI account used in every reset period, plus a searchable log of every request with its client, tokens, latency, cost and retries. Prometheus can scrape `/metrics` once you turn it on. |
| 🔔 **Hear about it first** | Webhook, Feishu and Telegram alerts when an account nears its quota or keeps failing, a key nears its spending limit, an egress proxy trips, or unused quota is about to reset. |
| 💳 **Control spend** | Client keys grouped under portal users, reusable quota templates, limits on cost, requests and tokens per 5 hours, day, week, month or in total, per-model limits, RPM, TPM and concurrency, per-model pricing, billing rates that discount or mark up a template, a user, a key or a model while you keep seeing the real cost, and optional self-service plans and top-ups paid with WeChat Pay or Alipay. |
| 🙋 **A page for your users** | A portal that shows what is left, where it went and whether the service is working, on a computer or a phone. Anyone holding a key can check it without signing in. Announcements go out now or on schedule, to everybody or to the people and keys you pick. |
| 🛡️ **Mind what leaves** | Privacy masking swaps keys, tokens, passwords and personal data for placeholders on the way out and restores them in the reply. Sensitive-word rules, IP access rules with automatic bans, and loop protection guard the rest. |
| 🏛️ **Built for teams** | Tenants, admin members, ready-made roles for operations, channels, finance and read-only access, custom roles down to `resource.action`, and an audit trail for security-sensitive changes. The menu follows each member's permissions. |
| 🖥️ **Operate from the browser** | A `/manage` control panel to add accounts with guided sign-in or credential import, edit config visually, manage models and pricing, and check for updates, in English, Simplified Chinese and Russian. |
| 🌐 **Grow past one machine** | Several nodes can share one PostgreSQL, take over from each other and roll out updates one at a time. |

## How a request flows

```mermaid
flowchart LR
    subgraph clients["Your tools"]
        cc["Claude Code"]
        cx["Codex CLI"]
        gc["Gemini CLI"]
        oa["Any OpenAI-compatible client"]
    end

    subgraph relay["CliRelay :8317"]
        auth["Client key<br/>portal user · quota template"]
        quota["Quotas & rate limits<br/>sensitive words"]
        route["Channel group routing<br/>scheduling · cooldown · failover"]
        exec["Provider executors<br/>privacy masking · protocol translation"]
        auth --> quota --> route --> exec
    end

    subgraph upstreams["Upstream accounts"]
        oauth["OAuth accounts<br/>Claude · Codex · Gemini · Antigravity · Grok · Qwen · Kimi · iFlow"]
        keys["Provider keys<br/>OpenAI-compatible · Vertex · Bedrock · OpenCode Go · ClinePass · Ollama Cloud"]
    end

    clients --> auth
    exec --> oauth
    exec --> keys
    relay -. "request logs, usage rollups" .-> pg[("PostgreSQL")]
    relay -. "cache, locks, limits" .-> rd[("Redis")]
```

1. **Authenticate.** A client key resolves to its portal user and quota template, which decide the allowed channel groups, models and quotas.
2. **Admit.** Cost, request and token limits for every window, RPM, TPM and concurrency are checked before anything reaches an upstream, for HTTP and for each Responses WebSocket turn alike. Sensitive words are checked here too, where they are set.
3. **Route.** The request goes to a healthy channel (an AI account or a provider key) inside the allowed groups, following the group's scheduling; failures cool the channel down and fail over to the next one, and then to the next member when the client asked for a virtual model.
4. **Translate and record.** The executor speaks the upstream's protocol and streams the answer back. Where masking is on, private values leave as placeholders and are restored in the reply. It then writes a request log row and usage rollups that power the dashboards.

## A tour of the control panel

The control panel ([kittors/codeProxy](https://github.com/kittors/codeProxy)) is served by CliRelay at `/manage`. The screenshots follow its own navigation and show the current version with made-up sample data; no real account, key or address appears in them.

### Observability

| Monitor center: traffic and reliability over time | Monitor center: rankings, traffic flow and active hours |
| :-- | :-- |
| <img src="docs/images/readme-showcase/monitor-center-trends.png" width="100%" alt="Traffic and reliability trend, latency distribution and failure analysis" /> | <img src="docs/images/readme-showcase/monitor-center-flow.png" width="100%" alt="Model ranking, traffic flow from portal users to channels, and active hours" /> |

| Dashboard | Request logs |
| :-- | :-- |
| <img src="docs/images/readme-showcase/dashboard.png" width="100%" alt="Dashboard with request, token, cost and cache KPIs and a live system monitor" /> | <img src="docs/images/readme-showcase/request-logs.png" width="100%" alt="Request log table with channel, user, cache and token columns" /> |

| Quota usage by reset period | Quota usage by day |
| :-- | :-- |
| <img src="docs/images/readme-showcase/usage-board.png" width="100%" alt="Each AI account with its reset periods as usage curves" /> | <img src="docs/images/readme-showcase/usage-board-daily.png" width="100%" alt="Daily quota share per account as a heatmap, next to the users behind it" /> |

| Server nodes | Privacy masking |
| :-- | :-- |
| <img src="docs/images/readme-showcase/server-nodes.png" width="100%" alt="Two server nodes and the database, each on one card" /> | <img src="docs/images/readme-showcase/privacy-masking.png" width="100%" alt="Masked values flowing from clients to channels, with a list of recent requests" /> |

- **Monitor center** answers four questions at a glance: is it healthy, is it slow, what is failing, and where is traffic going.
  - The health score combines success rate, the share of traffic on failing channels and P95 latency against the previous period, and explains each check.
  - **Requests in flight** lists what is being answered right now, the stage each request is in and how long it has been there, so a stuck one stands out.
  - Six tiles cover requests, success rate, P95 latency, time to first token, tokens with cache hit rate, and cost, each with a period-over-period change and a sparkline.
  - Below them: a trend view, the latency distribution (P50 / P90 / P95 / P99), failures by channel, model or portal user, model / channel / user rankings, a traffic-flow diagram and a weekday × hour heatmap. Click any row to filter the whole page.
- **Dashboard** summarises requests, success rate, tokens, cost, failures and cache ratio for today, 7 or 30 days, next to a live system monitor (CPU, memory, disk, database and log storage).
  - **Server nodes** has one card per node: CPU (running and stolen by the hypervisor), memory, disks, quota and throttling, traffic, egress, and the database and Redis round trips. Whatever is off colours its card; the details open in place.
  - The **Database** card next to them shows connections against the limit, WAL, replication and archive connections, long transactions, lock waits and cache hit ratio. A database on its own machine reports CPU and disks through `clirelay-hostagent` ([multi-instance deployment §4.10](docs/multi-instance-deployment.md#410-node-disk-and-database-monitoring)).
- **Quota usage** follows the quota of each AI account.
  - One block per reset period shows how far the quota was used, what it cost and whether the reset came early. The current period also shows what a full quota is worth at this pace.
  - Below it, usage per day as a share of the quota, cost, requests or tokens, by account or by user. Pick an account or a day to see who used it.
- **Request logs** list every call with its channel, portal user and key, the client that sent it, cache / input / output tokens, latency and cost. Filter by user, model, channel, client and status, follow each retry, and open the request and response bodies when body storage is enabled.
- **Privacy masking** shows how many values were replaced, which client sent them and which channel each request went to. It is off until a tenant turns it on.

<details>
<summary><b>More monitor-center views</b></summary>

| Model performance, channel health and portal users | Dark theme |
| :-- | :-- |
| <img src="docs/images/readme-showcase/monitor-center-rankings.png" width="100%" alt="Model performance table with latency, first token, speed, tokens and cost" /> | <img src="docs/images/readme-showcase/monitor-center-dark.png" width="100%" alt="Monitor center in the dark theme" /> |

</details>

### Upstream access and portal users

| Add an AI account | Import credentials you already hold |
| :-- | :-- |
| <img src="docs/images/readme-showcase/add-ai-account.png" width="100%" alt="Add AI account dialog grouped by browser sign-in, device code and credential import" /> | <img src="docs/images/readme-showcase/credential-import.png" width="100%" alt="Refresh token import with risk notice, steps and bulk paste" /> |

| AI accounts | AI providers |
| :-- | :-- |
| <img src="docs/images/readme-showcase/ai-accounts.png" width="100%" alt="AI account cards with plan badges, success rate and quota windows" /> | <img src="docs/images/readme-showcase/ai-providers.png" width="100%" alt="Provider key cards grouped by upstream type" /> |

| Portal users | Quota templates |
| :-- | :-- |
| <img src="docs/images/readme-showcase/portal-accounts.png" width="100%" alt="Portal users with keys, quota template, quota and spend" /> | <img src="docs/images/readme-showcase/portal-account-permissions.png" width="100%" alt="Reusable quota templates with channel groups, quotas and system prompts" /> |

| Content moderation | Alerts |
| :-- | :-- |
| <img src="docs/images/readme-showcase/content-moderation.png" width="100%" alt="Sensitive words of the platform, a tenant, its keys and its portal users" /> | <img src="docs/images/readme-showcase/alerts.png" width="100%" alt="Alert rules for egress, quota, failures and spending" /> |

- **Add AI account** groups every way in by what you will do (sign in with a browser, enter a device code, or import a credential) and walks through the steps that provider actually has, including which address to copy back and why the landing page does not load.
- **Credential import** turns a held credential (Claude session key, Codex or Antigravity refresh token, Grok SSO cookie) into an account. It explains where to find each one and what handing it over means, accepts many at once, and retries failed rows on their own.
- **AI accounts** show each OAuth account with its plan, quota windows, success rate and subscription expiry; **AI providers** hold API-key upstreams with base URL, headers, proxy binding and per-key model lists.
- **Portal users** own one or more client keys that share a quota; **quota templates** bundle channel groups, models, limits, per-model rules and an optional system prompt, so a new user is set up in one pick and everyone on the template follows later changes. A template can hand out a total allowance too, and you can add to it for one person.
- **Billing rates** sit on a quota template, a user or a single key, and can differ by model; the level closest to the request wins. What users see and what their quota is charged is after the rate, while your statistics, request logs and AI account spending always show the real cost.
- **Announcements** go out at once or at a set time and come down by themselves if you like: to everybody, all portal users, all keys, or the ones you choose. Past ones stay on record and can be published again.
- **Tenants** come with a sign-in address, username and password to hand over. A platform administrator can rename a tenant's administrator or set a new password at any time, and tenant administrators can do both for themselves.
- **Content moderation** checks requests against sensitive words and regular expressions, in order: platform, tenant (with per-key changes), then the portal user's own list. A later set can add hits but never switch off an earlier one. Moderation profiles can also call a moderation model, and can be tested against sample text first.
- **Alerts** (under *System Settings*) go to a webhook, Feishu or Telegram, with a cooldown between repeats and one threshold per rule.

### Models and routing

| Model plaza | Model catalog |
| :-- | :-- |
| <img src="docs/images/readme-showcase/model-plaza.png" width="100%" alt="Model plaza cards with capabilities, sources and per-million pricing" /> | <img src="docs/images/readme-showcase/model-catalog.png" width="100%" alt="Model library with automatic price updates and the catalog sync" /> |

| Channel groups | Outbound proxies |
| :-- | :-- |
| <img src="docs/images/readme-showcase/channel-groups.png" width="100%" alt="Channel groups with health, members and scheduling" /> | <img src="docs/images/readme-showcase/outbound-proxies.png" width="100%" alt="Reusable outbound proxy pool with latency probes" /> |

- **Model plaza** shows every model the current tenant can reach, with capabilities, the channels that serve it and its price per million tokens.
- **Model catalog** is where models, owners, capabilities and pricing are maintained, with an optional OpenRouter sync and a built-in model test. Prices are checked against OpenRouter every 30 minutes and what changed is listed; a price you set by hand is left alone. When you fill in or change a price yourself, recent costs are recalculated.
- **Virtual models** give clients one name served by several real models, tried in order or by weight. If a member has no account free or its upstream fails, the next one takes over before anything has reached the client.
- **Channel groups** decide which channels a key may use and how traffic is spread inside the group; groups can follow new upstream models automatically. The same page shows how much quota each account pool has left and when it would run out, and **Simulate a request** shows where a key's request for a model would go, and why, without sending it.
- **Image and video models** can be tried from the panel; clients reach them at `/v1/images/generations`, `/v1/images/edits` and `/v1/videos/generations`.
- **Outbound proxies** are defined once and bound to the accounts or provider keys that need a fixed egress IP. When a proxy stops working, a breaker answers its requests at once instead of letting them hang, and probes it until it recovers.

### Admin and tenants

| Tenants | Admin members |
| :-- | :-- |
| <img src="docs/images/readme-showcase/tenants.png" width="100%" alt="Tenant list with status, expiry and version" /> | <img src="docs/images/readme-showcase/users.png" width="100%" alt="Admin members of the effective tenant with roles and last sign-in" /> |

| Admin roles | Audit logs |
| :-- | :-- |
| <img src="docs/images/readme-showcase/roles-permissions.png" width="100%" alt="Built-in and custom roles with permission counts" /> | <img src="docs/images/readme-showcase/audit-logs.png" width="100%" alt="Audit trail of security-sensitive changes with actor, action and result" /> |

- **Tenants** carry their own accounts, keys, routing and data, with a lease period; administrators switch the effective tenant from the header.
- **Admin roles** decide the pages, buttons and API calls each member gets. Ready-made ones cover user operations, channels, finance and read-only access; or pick permissions such as `providers.test` and `models.write` yourself. See [admin members and roles](https://kittors.github.io/CliRelay/en/admin/roles).
- **Audit logs** record who changed what, from where, and whether it succeeded.
- **IP access control** allows or blocks addresses and can ban a source after repeated failed sign-ins or bad keys.

### System

| Visual config editor | System info |
| :-- | :-- |
| <img src="docs/images/readme-showcase/config-visual-editor.png" width="100%" alt="Config page with group tabs, section chips and the low-resource profile" /> | <img src="docs/images/readme-showcase/system-info.png" width="100%" alt="System info with endpoints, versions and the update check" /> |

| Menu management | Sign-in |
| :-- | :-- |
| <img src="docs/images/readme-showcase/menu-management.png" width="100%" alt="Menu visibility, ordering and required permission per entry" /> | <img src="docs/images/readme-showcase/login.png" width="100%" alt="Sign-in page" /> |

- **Config** edits the running configuration through grouped forms with inline validation, or as YAML in the source editor; a recommended low-resource profile tunes small hosts in one click.
- **System info** shows the API and management endpoints, backend and panel versions, and checks for updates.
- **Menu management** sets the order, names and visibility of the menu for the whole installation, and which permission each entry requires.

## A page for your users

People who only use the gateway never need the control panel. CliRelay serves them two pages:

| Page | Address | Sign-in |
| :-- | :-- | :-- |
| **User portal** | `http://your-host:8317/manage/portal` | Username and password of the portal user |
| **Key usage** | `http://your-host:8317/manage/key` | None, the API key is enough |

<p align="center">
  <img src="docs/images/readme-showcase/portal-home.png" width="100%" alt="User portal home: remaining quota shown as a water tank next to the service status board" />
</p>

| Requests | My keys |
| :-- | :-- |
| <img src="docs/images/readme-showcase/portal-requests.png" width="100%" alt="Portal request list with an opened receipt and its retry steps" /> | <img src="docs/images/readme-showcase/portal-keys.png" width="100%" alt="Portal keys as key tags, each with its own security print, limits and spend" /> |

| Plans and top-ups | On a phone |
| :-- | :-- |
| <img src="docs/images/readme-showcase/portal-billing.png" width="100%" alt="Portal billing page with plans and payment methods" /> | <img src="docs/images/readme-showcase/portal-mobile.png" width="100%" alt="The portal on three phones: pulling down to refresh, the request list, and the side sheet with accounts, language and theme" /> |

- **What is left** in each quota window, when it resets, and whether it lasts at the current pace — with what they used today, how many requests are left and how much money is left.
- **Whether the service is working**, per upstream and over the last 24 hours. The board names no account and no channel. It is off by default; turn it on under *Portal Settings*.
- **Codex quota resets**: when the account pool last got its quota back ahead of schedule, and when the next refill is due.
- **How the account pool refills**, once you allow it: how much of the weekly quota went each day, when it was reset, and what comes back over the next seven days, per upstream. Shares only.
- **Every request** with its tokens, time to first token, cost and retries.
- **Your announcements** at the top of the page, important ones first.
- **Keys they manage themselves**: create, limit, set a billing rate, rotate and disable. Several keys can share a key template of the user's own and change with it. Many keys can be stacked on one ring and leafed through.
- **A phone layout of its own**: the page keeps itself up to date and refreshes on a pull; accounts, language and theme sit in a side sheet behind the avatar.
- **You decide what they see.** Today's usage, requests left, the balance, the cost of each request, the status board, quota resets, reset periods of the account pools, key management, limits on their keys, key templates, privacy masking and billing each have a switch. Set it for everybody, for one quota template, for one user or for one key; sensitive words are granted per user. Billing collects WeChat Pay and Alipay payments through XunhuPay.

To let someone in, create them under *Portal Users → New user*. The panel then shows a ready-made invitation with the address, username and password to copy and send. The [portal guide](https://kittors.github.io/CliRelay/en/use/portal) is written for them.

## Supported providers

| Provider / channel | How it connects | Notes |
| :-- | :-- | :-- |
| Anthropic Claude | OAuth (browser or code page), session-key import, API key | Claude Code and Claude-compatible clients; Messages and Responses entrypoints |
| OpenAI Codex | OAuth, refresh-token import, API key | Responses over HTTP and WebSocket, image generation, and a [model catalog endpoint](https://kittors.github.io/CliRelay/en/reference/codex-model-catalog) for Codex CLI and Desktop |
| Google Gemini | OAuth (Gemini CLI), API key | Gemini CLI and AI Studio style flows |
| Antigravity | OAuth, refresh-token import | Gemini and Claude model families, quota warmup |
| Vertex AI | Service-account JSON, API key | Custom base URL, headers, aliases and exclusions |
| AWS Bedrock | API key or SigV4 | Region-aware Bedrock Runtime with Claude model mappings |
| xAI / Grok | OAuth, SSO-cookie import | Grok CLI identity, quota metadata, image and video generation |
| Qwen | Device code | Qwen Code style sign-in |
| Kimi | Device code | Kimi CLI identity headers |
| iFlow | OAuth, cookie | iFlow and related model families |
| OpenCode Go | API key | Usage windows read with the same key; vision fallback model |
| ClinePass | API key | OpenAI-compatible routing with model-access control |
| Ollama Cloud | API key | OpenAI-compatible routing with model-access control |
| Command Code | API key | Plan usage windows and model access |
| OpenAI-compatible upstreams | API key | OpenRouter and any service that speaks Chat Completions. Z.ai and BigModel Coding Plan quotas are read automatically from their coding base URLs |
| Amp | Upstream key and model mappings | Amp CLI and IDE integration |

## Quick start

Docker Compose is the recommended installation. It starts CliRelay, PostgreSQL 15, Redis 7 and the updater sidecar.

```bash
git clone https://github.com/kittors/CliRelay.git
cd CliRelay
# Linux bind mounts need write access for the non-root container user:
# sudo chown -R 10001:10001 auths logs data
docker compose up -d
```

On the first start, the `clirelay-init` service creates `.env` and `config.yaml` if they are missing and generates the secrets it needs (`CLIRELAY_ADMIN_PASSWORD`, `CLIRELAY_POSTGRES_PASSWORD`, `CLIRELAY_UPDATER_TOKEN`). Existing non-empty values are kept.

| What | Where |
| :-- | :-- |
| API endpoint | `http://localhost:8317` |
| Control panel | `http://localhost:8317/manage`, sign in as `admin` with `CLIRELAY_ADMIN_PASSWORD` from `.env` |
| Logs | `docker compose logs -f cli-proxy-api` |
| Restart / stop | `docker compose restart cli-proxy-api` / `docker compose down` |
| Terminal UI | `docker compose exec cli-proxy-api ./cli-proxy-api -tui` |

Then, in the control panel:

1. **Add an upstream.** *AI Accounts → Add AI account* to sign in with a subscription or import a credential, or *AI Providers* for an API key.
2. **Create a client key.** *Portal Users → New user*; each portal user holds one or more keys. A fresh install ships with no client key and rejects client requests until you create one; the `your-api-key-*` values in `config.example.yaml` are placeholders that are always rejected.
3. **Point your tools at CliRelay.** See below.

> [!NOTE]
> The container runs as `10001:10001`; `config.yaml` must be readable by it, and writable if you want to save config from the panel. If a Synology/DSM shared-folder ACL blocks the entrypoint's `chown`, fix ownership on the host and restart `cli-proxy-api`. If you pre-set `CLIRELAY_ADMIN_PASSWORD`, use at least 12 characters with an upper-case letter, a lower-case letter and a symbol; a weaker value is replaced on the next start.

## Connect your tools

Use a client key created in the panel wherever a tool expects an API key.

**Claude Code**

```bash
export ANTHROPIC_BASE_URL=http://localhost:8317
export ANTHROPIC_AUTH_TOKEN=sk-your-client-key
claude
```

**Codex CLI and Desktop** (`~/.codex/config.toml`)

```toml
model_provider = "clirelay"

[model_providers.clirelay]
name = "CliRelay"
base_url = "http://localhost:8317/v1"
env_key = "CLIRELAY_API_KEY"
wire_api = "responses"
# Optional: list the models your key can reach (tested with Codex CLI 0.179.0)
model_catalog_url = "http://localhost:8317/v1/codex/model-catalog"
```

```bash
export CLIRELAY_API_KEY=sk-your-client-key
codex
```

**Any OpenAI-compatible client**

```bash
curl http://localhost:8317/v1/chat/completions \
  -H "Authorization: Bearer sk-your-client-key" \
  -H "Content-Type: application/json" \
  -d '{"model": "gpt-5.6-sol", "messages": [{"role": "user", "content": "Hello"}]}'
```

Use any model name listed in *Model Plaza*. To send a tool through one channel group, put the group's path before `/v1`, for example `http://localhost:8317/coding/v1`. More client setups are described in the upstream guides at [help.router-for.me](https://help.router-for.me/).

## Configuration essentials

Unless noted, these can be changed on the panel's **Config** page or in `config.yaml`; [`config.example.yaml`](config.example.yaml) describes every option.

| Setting | What it controls |
| :-- | :-- |
| `port`, `host` | Where the API and panel listen (default `8317`, all interfaces). |
| `remote-management` | Whether the management API accepts non-local callers, whether `/manage` is served, and which repository the panel updates from (`panel-github-repository`, default `kittors/codeProxy`). |
| `request-retry`, `max-retry-interval`, `quota-exceeded` | How many times a failed request is retried and what happens when an account's quota runs out. |
| `account-concurrency` | How long a request waits when every account is at its concurrency limit (30 seconds by default). |
| `account-status-refresh` | How often account quotas are read again in the background (every 15 minutes by default). |
| `proxy-url` | The global outbound proxy. Per-account proxies are managed under *Outbound Proxies*. |
| `request-log-storage` | Whether full request / response bodies are kept, for how long and up to what size (30 days and 1 GB once on). Off by default; metadata and request details are always recorded. |
| `auto-update` | Update checks and the channel they follow (`main` by default, `dev` for preview builds). |
| `codex-upstream-incremental`, `codex-image-files` | Send Codex only what a turn adds, and upload repeated screenshots once, to save upstream traffic. Both are off by default. |
| `cors-allow-origins` | Browser and extension origins allowed to call the API. |

> [!IMPORTANT]
> Routing, the proxy pool, client keys and quota templates live in the database. The first start imports them from `config.yaml` and removes them from the file; edit them in the panel from then on.

```yaml
# Keep full bodies for 7 days, capped at 2 GB
request-log-storage:
  store-content: true
  content-retention-days: 7
  max-total-size-mb: 2048

# Follow dev builds, or turn update checks off
auto-update:
  enabled: true
  channel: dev
```

Config and credential storage can also live in PostgreSQL, Git or an S3-compatible object store instead of local files, selected through environment-based bootstrap settings.

## Deployment options

| Setup | When to use it | Guide |
| :-- | :-- | :-- |
| Single node, Docker Compose | Personal use, small teams, NAS | [Quick start](#quick-start) · [Production checklist](https://kittors.github.io/CliRelay/en/deploy/production-checklist) |
| Behind nginx or another reverse proxy | Public HTTPS, custom domain | [Reverse proxy and HTTPS](https://kittors.github.io/CliRelay/en/deploy/reverse-proxy) |
| Several nodes sharing one PostgreSQL | Spreading traffic, automatic failover, rolling deploys | [Multi-instance deployment](https://kittors.github.io/CliRelay/en/deploy/multi-instance) · [Node bootstrap (Chinese)](docs/multi-instance-node-bootstrap_CN.md) |

Online updates run through the updater sidecar: the panel shows the target version, each stage as it happens, and the result, and reconnects on its own if the API restarts during the update.

## Architecture

```text
CliRelay/
├── cmd/                      # Server entry point, plus the DNS watcher and database host agent
├── internal/api/             # HTTP server, management routes, middleware
├── internal/auth/            # Provider OAuth, cookie and device-code flows
├── internal/runtime/         # Executors per provider, scheduling, cooldown
├── internal/translator/      # OpenAI ⇄ Anthropic ⇄ Gemini ⇄ Responses translation
├── internal/identity/        # Tenants, users, roles, permissions, menus, audit logs
├── internal/enduser/         # Portal users, their keys and quota templates
├── internal/contentmoderation/ # Sensitive words, moderation profiles, privacy masking
├── internal/alerting/        # Alert rules and delivery
├── internal/cluster/         # Node membership, leader election, shared state
├── internal/usage/           # Request logs, rollups, monitor endpoints, retention
├── internal/config/          # Config parsing, defaults, migrations
├── internal/store/           # Local, Git, PostgreSQL and object-store persistence
├── internal/managementasset/ # /manage panel hosting and asset sync
├── internal/tui/             # Terminal management UI
├── sdk/                      # Embeddable Go SDK, handlers and executors
├── deploy/                   # Cluster and single-node building blocks
└── docker-compose.yml        # Default container deployment
```

| Layer | Technology |
| :-- | :-- |
| Runtime | Go 1.26, Gin, Docker Compose |
| Data | PostgreSQL 15+ via Ent, Redis 7+ for rebuildable state |
| Proxy core | OpenAI Chat Completions and Responses, Anthropic Messages, Gemini; SSE and WebSocket |
| Operations | `/manage` web panel, Bubble Tea terminal UI, updater sidecar |

## Documentation

The full documentation is at **[kittors.github.io/CliRelay](https://kittors.github.io/CliRelay/en/)**, searchable and also in [Chinese](https://kittors.github.io/CliRelay/).

| You want to | Read |
| :-- | :-- |
| Install it for the first time | [Quick start](https://kittors.github.io/CliRelay/en/start/quick-start) |
| Tell admin members, portal users and keys apart | [Who uses which entrance](https://kittors.github.io/CliRelay/en/start/people) |
| Just use the gateway | [User portal](https://kittors.github.io/CliRelay/en/use/portal) · [Tools](https://kittors.github.io/CliRelay/en/use/tools) |
| Hand out admin permissions | [Admin members and roles](https://kittors.github.io/CliRelay/en/admin/roles) · [Permission table](https://kittors.github.io/CliRelay/en/reference/permissions) |
| Manage users and quotas | [Portal users](https://kittors.github.io/CliRelay/en/admin/portal-users) · [Quota templates](https://kittors.github.io/CliRelay/en/admin/quota-templates) · [Portal settings](https://kittors.github.io/CliRelay/en/admin/portal-settings) |
| Connect upstreams and route requests | [Upstream access](https://kittors.github.io/CliRelay/en/admin/upstreams) · [Groups and routing](https://kittors.github.io/CliRelay/en/admin/routing) |
| Deploy and upgrade | [Docker](https://kittors.github.io/CliRelay/en/deploy/docker) · [Reverse proxy](https://kittors.github.io/CliRelay/en/deploy/reverse-proxy) · [Upgrades](https://kittors.github.io/CliRelay/en/deploy/upgrade) · [Several nodes](https://kittors.github.io/CliRelay/en/deploy/multi-instance) |
| Look up a setting or an error | [Configuration](https://kittors.github.io/CliRelay/en/reference/config) · [Error codes](https://kittors.github.io/CliRelay/en/help/errors) · [Common questions](https://kittors.github.io/CliRelay/en/help/faq) |
| Embed the proxy in a Go program | [SDK](https://kittors.github.io/CliRelay/en/reference/sdk-usage) |

The sources live in [`website/`](website/); corrections are welcome. Its screenshots come from the released panel with made-up sample data; [`website/shots/shoot.ts`](website/shots/shoot.ts) retakes them. The CLIProxyAPI [guides](https://help.router-for.me/) and [management API](https://help.router-for.me/management/api) cover only what CliRelay inherited.

## Contributing

```bash
git clone https://github.com/kittors/CliRelay.git
cd CliRelay
git fetch origin
git switch -c feature/your-change origin/dev
# make your change, then
git push origin feature/your-change   # and open a pull request against dev
```

Please target pull requests at `dev`, not `main`; `main` is updated by releases. See [CONTRIBUTING.md](CONTRIBUTING.md) for the branch and merge workflow.

## License and acknowledgements

CliRelay is released under the [MIT License](LICENSE).

It stands on the core proxy logic of **[router-for-me/CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)**. Our thanks to the original project and all its contributors: their foundation made it possible to build the management layer, request logging, quota control and the control panel on top.

Privacy masking (`internal/privacymask`) is ported from **[yetone/magpie](https://github.com/yetone/magpie)**: its rules for finding keys, tokens, passwords and personal data, its placeholders and the way it puts values back in replies. Thank you to magpie's author and contributors; the ported files keep magpie's MIT copyright notice ([internal/privacymask/MAGPIE_LICENSE](internal/privacymask/MAGPIE_LICENSE)).
