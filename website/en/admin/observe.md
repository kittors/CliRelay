# Monitoring, logs and alerts

## I want to know…

| Question | Where |
| --- | --- |
| Is everything all right? | The health score in [Monitor](#is-everything-all-right) |
| Is a request stuck? | Requests in flight, in Monitor |
| Why did somebody just get an error? | [Request Logs](#why-did-somebody-just-get-an-error), failed ones only |
| Who spends the most? | [The filters of Request Logs](#who-spends-the-most), ranked by cost |
| Is there enough left on the accounts? | [Quota usage](#is-there-enough-left-on-the-accounts) |
| Can the server cope? | Server nodes and the database, on the Dashboard |

## Is everything all right

<Shot name="monitor" alt="The Monitor page">

1. **Health score**: 100 means all is well. Anything taken off is explained below it.
2. **Live traffic**: requests per minute over the last hour. A sudden drop to 0 deserves a look.
3. **Requests in flight**: started and not finished. One that has been running for very long is stuck.

</Shot>

## Why did somebody just get an error

Request Logs has one line per call.

<Shot name="logs" alt="The Request Logs page">

1. **Which days**: narrow it to today first.
2. **Failed ones only**: press Failed.
3. **Filters**: pick the person.
4. **Open the line** for the details.

</Shot>

Then:

<Shot name="log-failed" alt="A failed request, opened">

1. **View error details**: what the upstream said, word for word. Compare it with [Error codes](/en/help/errors).
2. **Request ID**: ask people to send you this. Searching for it is the quickest way.
3. **Channel**: which account it went to. If it is always the same one, that account is the problem.

</Shot>

## Who spends the most

Still in Request Logs, press Filters:

<Shot name="logs-filter" alt="The filters of Request Logs, with a number next to every person">

1. **Search**: with many people, type a name.
2. **What to look at**: people, models, accounts or tools.
3. **Requests or Cost**: switch to Cost, and the largest is at the top.

</Shot>

## Is there enough left on the accounts

Observability → Quota usage:

<Shot name="usage-board" alt="The Quota usage page: one row per account, one cell per day">

1. **Which number**: percentage used, cost, requests or tokens. Click a card to switch.
2. **One row per account, one cell per day**: the darker, the more was used.
3. **By person instead**: how much everybody used each day.

</Shot>

## Tell me when something happens

System Settings → Alerts:

<Shot name="alerts" alt="The Alerts page">

1. **The main switch**: nothing is sent while it is off.
2. **New channel**: where to send it: webhook, Feishu or Telegram. Send a test message after adding one.
3. **Rules**: what you want to hear about.

</Shot>

| Rule | Fires when |
| --- | --- |
| Account quota usage | an account has used 90% of a quota window |
| Account failures | an account fails for 10 minutes, or its login expires |
| Spending limits | a key or a user has used 90% of a limit |
| Egress proxy tripped | a proxy has been broken for 3 minutes |
| Use it before it resets | off by default: a long window is about to reset with much left |

Every threshold can be changed.

## Privacy masking

Turn it on when upstreams should not see keys, passwords or phone numbers. They are replaced with placeholders before a request leaves, and put back in the reply. People do not notice, and the upstream never sees the original. It is off by default.

<Shot name="masking" alt="The Privacy masking page">

1. **Settings**: choose what to mask, and add words of your own.
2. **What was masked**: from which tools at the top, to which upstreams at the bottom, with placeholders in between.

</Shot>

Paste some text into Try it on the settings tab to see what the upstream would get, then decide what to mask.

## Storing request bodies

What users send and what models answer is **not stored** by default. To troubleshoot, turn it on in `config.yaml` or on the Config page:

```yaml
request-log-storage:
  store-content: true
  content-retention-days: 7
  max-total-size-mb: 2048
```

Only admin members with the Read request bodies permission can see them. The database grows noticeably and bodies may be private, so turn it off when you are done.

## Prometheus

Turn on Config → Metrics endpoint, generate a token, and scrape `/metrics` with the settings shown there. While it is off, the address answers 404.
