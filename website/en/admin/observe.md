# Monitoring, logs and alerts

## I want to know…

| Question | Where |
| --- | --- |
| Is everything all right? | The health score at the top of Monitor, with the reasons below it |
| Who spends the most? | The rankings in Monitor, or the filters of Request Logs |
| Why did somebody just get an error? | Request Logs, filtered by user and failed status |
| How much is left on the accounts? | Quota usage |
| Is a request stuck? | Requests in flight, in Monitor |
| Can the server cope? | Server nodes and the database, on the Dashboard |

![Monitor](../../../docs/images/readme-showcase/monitor-center.png)

## Look up a request

Request Logs has one line per call: user, key, client, model, channel, tokens, duration and cost. Open it to see every retry, which account it went to and why it moved.

Under Filters, each entry has a number next to it. Switch it between **requests** and **cost** at the top right. With cost you see at a glance which user or model spent the most in the period.

When somebody reports an error, ask for the request ID. Searching for it is the quickest way.

## Storing request bodies

What users send and what models answer is **not stored** by default. To troubleshoot, turn it on in `config.yaml` or on the Config page:

```yaml
request-log-storage:
  store-content: true
  content-retention-days: 7
  max-total-size-mb: 2048
```

Only admin members with the Read request bodies permission can see them. The database grows noticeably and bodies may be private, so turn it off when you are done.

## Alerts

System Settings → Alerts. Add a way to be told (webhook, Feishu or Telegram), send a test message, then switch on rules:

| Rule | Fires when |
| --- | --- |
| Account quota usage | an account has used 90% of a quota window |
| Account failures | an account fails for 10 minutes, or its login expires |
| Spending limits | a key or a user has used 90% of a limit |
| Egress proxy tripped | a proxy has been broken for 3 minutes |
| Use it before it resets | off by default: a long window is about to reset with much left |

Every threshold can be changed.

## Prometheus

Turn on Config → Metrics endpoint, generate a token, and scrape `/metrics` with the settings shown there. While it is off, the address answers 404.

## Privacy masking

With Privacy masking on, secrets, tokens, passwords and personal data are replaced with placeholders before a request leaves, and put back in the reply. People do not notice, and the upstream never sees the original. It is off by default.

Paste some text into Try it on that page to see what the upstream would get, then decide what to mask.
