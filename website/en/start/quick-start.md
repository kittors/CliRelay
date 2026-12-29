# Quick start

Four steps, about ten minutes: install it, connect an AI account, create a user, send a first request. You need a machine with Docker and Docker Compose.

<Flow name="how" />

## 1. Install

```bash
git clone https://github.com/kittors/CliRelay.git
cd CliRelay
docker compose up -d
```

This starts CliRelay, PostgreSQL 15, Redis 7 and the updater. On the first start `clirelay-init` writes `.env` and `config.yaml` with random passwords and secrets.

::: tip Permission denied on Linux?
The container runs as `10001:10001`. If the mounted directories belong to somebody else, run this first:

```bash
sudo chown -R 10001:10001 auths logs data
```
:::

Read the administrator password:

```bash
grep CLIRELAY_ADMIN_PASSWORD .env
```

Open `http://your-host:8317/manage` in a browser and sign in.

<Shot name="login" alt="The sign-in box of the admin panel">

1. **Username**: `admin`.
2. **Password**: the one you just read.

</Shot>

## 2. Connect an AI account

CliRelay has no models of its own. It needs your Claude, ChatGPT or similar account behind it. In the menu on the left, open Upstream Access → AI Accounts and press Add AI account at the top right.

<Shot name="account-add" alt="The Add AI account dialog">

1. **Choose a vendor** you have a subscription with.
2. **Sign in**: their page opens. Sign in and allow access.
3. **A page that does not open is expected**: copy the whole address from the address bar.
4. **Paste it here.** That finishes it, and the account appears in the list.

</Shot>

If you have an API key and no subscription, enter it under AI Providers instead. More in [Connect upstreams](/en/admin/upstreams).

## 3. Create a user

A new installation has no keys, so nobody can use it yet. Create a user for yourself or somebody else: Portal & Users → Portal Users → New portal user. A display name is enough.

<Shot name="portal-user-created" alt="The details shown after a user is created">

1. **Portal address**: open it in a browser to see how much is left.
2. **Password**: shown only once, and changed on the first sign-in.
3. **Initial API key**: you need it in the next step, so copy it now.
4. **Copy invitation**: if it is for somebody else, press it and send them the whole text.

</Shot>

## 4. Send a request

Put in the key you just copied, and a model name from the Model Plaza:

```bash
curl http://localhost:8317/v1/chat/completions \
  -H "Authorization: Bearer sk-your-key" \
  -H "Content-Type: application/json" \
  -d '{"model": "gpt-5.6-sol", "messages": [{"role": "user", "content": "Hello"}]}'
```

If you get a reply, it works. Open Observability → Request Logs; the first row is yours.

<Shot name="logs" alt="The Request Logs page">

1. **Which days** to show. What you just sent is under Today.
2. **Failed ones only**: press this when something went wrong.
3. **Filters**: find a person, a model or an account.
4. **Open a row** to see which account served it, how much it used and what it cost.

</Shot>

## Next

- Connect Claude Code and Codex: [Tools](/en/use/tools)
- Tell the kinds of accounts apart: [Who signs in where](/en/start/people)
- Give a colleague access to the panel: [Admin members and roles](/en/admin/roles)
- Before you open it to others: [Production checklist](/en/deploy/production-checklist)
