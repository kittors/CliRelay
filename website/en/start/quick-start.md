# Quick start

Install it, connect one upstream, create one user and send a first request. It takes about ten minutes on a machine with Docker and Docker Compose.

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

Open `http://your-host:8317/manage` and sign in as `admin` with that password.

## 2. Connect an upstream

An upstream is whoever serves the models. Pick one way:

- **Sign in with a subscription** (Claude, Codex, Gemini and others): AI Accounts → Add AI account, then follow the steps on the page.
- **Use an API key**: choose a type under AI Providers and enter the key and address.

The Model Plaza then lists the models you can use. More in [Connect upstreams](/en/admin/upstreams).

## 3. Create a user

Portal Users → New portal user. A display name is enough; an empty username and password are generated.

After saving, a dialog shows the portal address, the username, the password and one API key. **The password and the key are shown only once.** Press Copy invitation and send the whole text to the person, or keep the key if it is for you.

A new installation has no keys, so every request is refused until you create one. That is expected.

## 4. Send a request

Use your own key, and a model name from the Model Plaza:

```bash
curl http://localhost:8317/v1/chat/completions \
  -H "Authorization: Bearer sk-your-key" \
  -H "Content-Type: application/json" \
  -d '{"model": "gpt-5.6-sol", "messages": [{"role": "user", "content": "Hello"}]}'
```

If you get a reply, it works. Request Logs shows which channel served it, how many tokens it used and what it cost.

## Next

- Connect Claude Code and Codex: [Tools](/en/use/tools)
- Tell the kinds of accounts apart: [Who signs in where](/en/start/people)
- Give a colleague access to the panel: [Admin members and roles](/en/admin/roles)
- Before you open it to others: [Production checklist](/en/deploy/production-checklist)
