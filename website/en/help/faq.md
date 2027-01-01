# Common questions

Find your symptom. Each entry says **where to look** and **what to do**.

## Cannot sign in

### "Incorrect username or password"

The most common reason is **the wrong door**. The panel and the portal have separate accounts and look different:

- A plain page with only a sign-in box is the **admin panel** at `/manage`, for people who run the gateway.
- The blue one with the little robot is the **portal** at `/manage/portal`, for people who use it.

The sign-in page links to the other side, and [these pictures](/en/start/people#what-the-three-doors-look-like) show both.

If it was the right door, check the **username** next: not the display name, and not the name of the tenant. Portal users are listed under Portal Users. A tenant administrator's username is under [Tenants](/en/admin/tenants), where a platform administrator can also rename the account and set a new password.

### "Too many failed attempts"

Wait as long as the page says, or have an administrator reset the password.

### The sign-up code does not arrive

Look in the spam folder, wait a minute and press Send again. One address gets at most 10 codes a day.

Still nothing? Ask the administrator to send a test email under Sign-up & Invites → Email. If it fails, the reason is shown there; see [The test email did not arrive](/en/admin/registration#the-test-email-did-not-arrive).

### The sign-in page does not offer sign-up

`/manage/portal` is for signing in only. To sign up you need the **sign-up link** from your administrator, which looks like `/manage/portal?tenant=…`.

If you used that link and there is still no sign-up, this tenant has not opened it, or something is still missing. The administrator sees what under Sign-up & Invites; see [Three steps](/en/admin/registration#three-steps).

### Somebody joined, but the reward did not arrive

See how far they are on the Invite page: most rules wait until the new user has used a little. The reward arrives about a minute after that.

An account without a total budget gets no reward, because there is nothing to add to. See [When rewards arrive](/en/admin/registration#when-rewards-arrive).

### Signed in, but "You have no role yet"

The account is fine; it only lacks a role. A tenant administrator picks one under Admin Members.

### The password of `admin` is lost

Another platform administrator resets it under Admin Members. Changing `CLIRELAY_ADMIN_PASSWORD` in `.env` does not help; it only counts while the database is empty.

## The page opens, but something is missing

### A menu entry or a button

Your role does not include it. What you see is what you may use. Ask a tenant administrator for another role; see [Admin members and roles](/en/admin/roles).

### The balance, service status, payments or new keys in the portal

Your administrator has not turned them on, or has turned them off for you or your quota template. Portal settings in your row under Portal Users tells them which; see [Only for some people](/en/admin/portal-settings#only-for-some-people).

## Requests fail

The words in the error message tell you whom to ask:

<Flow name="blame" />

### 401 `Invalid API key`

The key is wrong or disabled. Check in this order:

1. Are some characters missing, or are there spaces around it?
2. Did you copy `sk-your-key` or `your-api-key-*` from an example? Those are never accepted.
3. Is the key or its owner disabled? Administrators see that under Portal Users.

### 402 `subscription_expired`

The plan has ended. Renew it in the portal.

### 403 `model_not_allowed`

This key may not use the model. Administrators check "Access scope" in the quota template.

### 403 `model_not_allowed_by_channel_group`

The model is allowed, but this channel group does not serve it. Channel Groups → Simulate a request shows which group stops it.

### 403 `provider_access_frozen`

An upstream refused your request over content safety, and your use of that upstream has been stopped. The others keep working. The message gives the reason; ask an administrator to release it.

### 404 `model_not_found`, or 502 `unknown provider for model`

The first means an administrator switched the model off. The second means no upstream offers it, usually because the name is misspelled. `/v1/models` lists what is available.

### 429 with `limit_exceeded` or `quota_exceeded`

**Your own quota** is used up. The message says which one, how much was used and how much is allowed. Wait for the reset or ask for more. The full list is in [Error codes](/en/help/errors).

### 429 `model_cooldown`

Not your quota: **every upstream account** that serves this model is resting. Wait as long as `Retry-After` says. If it happens often, there are too few accounts.

### 500 with `auth_not_found` or `auth_unavailable`

No account can take the request. Administrators check in this order:

1. Is there an account for this vendor under AI Accounts, and is it enabled and valid?
2. Is that account in the channel group the user may use?
3. Channel Groups → Simulate a request says outright why nothing could be chosen:

<Shot name="simulation" alt="The result of a simulated request">

1. **Whose key**: the person who got the error.
2. **Which model** they asked for.
3. **The result**: green when it works; otherwise it says where it stopped.
4. **Every check on the way**: fix the one that did not pass.
5. **An account that was not chosen**, with the reason, such as how long it still rests.

</Shot>

### The tool cannot connect at all

Usually the address is wrong. Claude Code and Gemini CLI take it **without** `/v1`; Codex and OpenAI-compatible tools **with** it. See [Tools](/en/use/tools).

### The reply arrives all at once

Something in between is buffering. In nginx set `proxy_buffering off`; see [Reverse proxy](/en/deploy/reverse-proxy).

### Codex gets slower as the conversation or its screenshots grow

Check `~/.codex/config.toml` for `supports_websockets = true`. Without it, every turn uploads the whole conversation again, earlier screenshots included. Add it and restart Codex; see [Codex CLI and Desktop](/en/use/tools#codex-cli-and-desktop).

### 413 with long conversations or images

The reverse proxy limits the size of a request. In nginx set `client_max_body_size 128m`.

## Quota or cost looks wrong

### The cost is 0

The model has no price. Add one in the Model Catalog, and the cost of the last few days is worked out again.

### A user sees another amount than I do

They have a [billing rate](/en/admin/quota-templates#billing-rate). The panel always shows the real cost; what users see, and what their quota is charged, is after the rate. Open the request under Request Logs to see both.

### "Today" does not match my count

Check `timezone` in `config.yaml`. Empty uses the server's time zone, which is UTC in many containers.

### I changed a quota template and one person did not follow

They may not be on a template; their quota was set by hand. Open them under Portal Users.

## After an upgrade

### It keeps saying there is a new version

Usually the panel is fetched from the wrong repository. See [Upgrades and panel versions](/en/deploy/upgrade#it-keeps-saying-there-is-a-new-version).

### People on a custom role can no longer download credentials or see keys

That is intended; see [Upgrading from an older version](/en/admin/roles#upgrading-from-an-older-version).

### Menu entries moved

They are grouped differently: everything for your users is under Portal & Users, everything about upstreams under Upstream Access. Names were settled too:

| Before | Now |
| --- | --- |
| Users | Admin Members |
| Roles & Permissions | Admin Roles |
| Portal Accounts | Portal Users |
| Portal Account Permissions, permission profiles | Quota Templates |

## It does not start

### The container keeps restarting

```bash
docker compose logs --tail 100 cli-proxy-api
tail -100 logs/main.log
```

Usually a directory cannot be written:

```bash
sudo chown -R 10001:10001 auths logs data
docker compose restart cli-proxy-api
```

### Permission denied on a Synology NAS

The ACL of the shared folder is in the way. Allow access to `auths`, `logs`, `data` and `config.yaml` in DSM. See the [production checklist](/en/deploy/production-checklist).

## Still stuck

[Open an issue on GitHub](https://github.com/kittors/CliRelay/issues) with both versions (System Info shows them), the exact error and how to reproduce it. **Do not paste keys, credentials or a whole configuration file.**
