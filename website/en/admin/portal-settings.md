# Portal settings

Portal & Users → Portal Settings decides what **every user** gets to see in the portal. Where some people should differ, change it in their [quota template](/en/admin/quota-templates#portal-features).

## Addresses to share

| Address | For |
| --- | --- |
| `/manage/portal` | people with a username and password |
| `/manage/key` | people who only have a key |

Copy address at the top right copies the full address. The older `/manage/apikey-lookup` and `/manage/apikey-usage` redirect here, so links you already sent keep working.

## Notice

Write a sentence and press Publish. It appears at the top of the portal and the key lookup page, folds to one line once somebody presses Got it, and opens again only when you change it. Take down removes it.

For a typo, tick Small correction, and people who pressed Got it are not shown it again.

## What the portal has

One switch per feature. It takes effect as soon as you flip it; there is nothing to save. The switches are grouped by where people see them.

**Usage page**

| Feature | What people see | At first |
| --- | --- | --- |
| Service status | Whether each upstream works now and how the last 24 hours went. Never the names of accounts or channels, request counts or amounts | off |
| What the account pools have left | The percentage each pool has left. Needs Service status | off |
| Daily use and return of the pools | How much of each pool goes every day and when it comes back. Needs What the account pools have left, which can be worked out from it | off |
| Codex quota resets | Whether Codex refilled quotas early, and when the next one is likely | off |

**My keys**

| Feature | What people see | At first |
| --- | --- | --- |
| Manage their own keys | They create, change, rotate and delete their keys. When off, they can look and copy | on |

**Pages of their own**

| Feature | What people see | At first |
| --- | --- | --- |
| My sensitive words | They add sensitive words to their own requests. To give or withhold it for one person, use Content Moderation → Sensitive words | on |
| Privacy masking | What was masked in their own requests. Off only hides the record; masking goes on | on |
| Top up and renew | They buy a plan themselves. While something is still missing, the row says what | on |

## Why somebody does not see a feature

Portal & Users → Portal Users, then Portal features in that person's menu. It lists what they get, and whether the portal settings or their quota template decide it.

## Who can change this page

Whoever holds the tenant settings permissions. Among the ready-made roles that is the tenant administrator only. The exceptions in a quota template belong to whoever may edit templates, so the user operator can change those.
