# User portal and key lookup

This page is for people who **use** the gateway. You need one of these:

| You have | Open | You see |
| --- | --- | --- |
| a username and password | `http://your-host/manage/portal` | everything: quota, requests, your keys, available models |
| only a key | `http://your-host/manage/key` | the quota and usage of that key |

Ask your administrator for the host name. The older addresses `/manage/apikey-lookup` and `/manage/apikey-usage` still work and take you to the new ones.

![User portal home](../../../docs/images/readme-showcase/portal-home.png)

## The first sign-in

You are asked to choose your own password: at least 12 characters with an upper-case letter, a lower-case letter and a symbol.

A few wrong attempts in a row lock the sign-in for a while; the page says how long. If you forgot the password, ask your administrator to reset it.

## How much is left

The water tank on the first page is what you have left. A quota may be counted over several periods; click to switch between them:

| Period | Comes back |
| --- | --- |
| 5 hours | five hours after your first request |
| Today | the next day |
| This week | on Monday |
| This month | on the 1st |
| Total | never by itself |

With several limits set, the first one you reach stops you. Next to it is an estimate of whether you will make it to the reset at your current pace.

## My keys

- **Use one key per tool and per computer.** You can then see their costs separately, and losing one means replacing only one.
- You can copy a key again on this page at any time.
- A key can have a smaller limit of its own. All keys share the quota of the account.
- If a key may have leaked, press Rotate key. The old one stops working at once; put the new one into your tools.

No button to create a key? Your administrator manages the keys; ask them.

## Requests

Every request with its model, duration, tokens and cost. Open one to see whether it was retried.

You will not find the text of your requests here. That is normal: the gateway does not store it by default.

## When it does not work

Look for a red or yellow notice on the page, then check [Common questions](/en/help/faq). When you write to your administrator, include the **request ID** and **roughly when** it happened.
