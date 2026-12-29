# Portal settings

Portal & Users → Portal Settings decides what **every user** gets to see in the portal. Where some people should differ, change it in their [quota template](/en/admin/quota-templates#portal-features).

The notice and the switches are on the left. The picture on the right is the portal as people see it: flip a switch and its place in the picture fills in, or turns into a dashed outline. A dashed outline is something people cannot see now.

## Addresses to share

| Address | For |
| --- | --- |
| `/manage/portal` | people with a username and password |
| `/manage/key` | people who only have a key |

Both addresses are under the picture, with buttons to copy or open them. The older `/manage/apikey-lookup` and `/manage/apikey-usage` redirect here, so links you already sent keep working.

## Notice

Write a sentence and press Publish. It appears at the top of the portal and the key lookup page, folds to one line once somebody presses Got it, and opens again only when you change it. Take down removes it.

For a typo, tick Small correction, and people who pressed Got it are not shown it again.

## What the portal has

One switch per feature. It takes effect as soon as you flip it; there is nothing to save. The switches are grouped by where people see them. A switch that needs another one stays folded away until you turn that one on.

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

Portal & Users → Portal Users, then Portal features in that person's menu. It lists what they get. Where they differ from everybody else, it says what decided it; anything without a reason follows the portal settings.

## Who can change this page

Whoever holds the tenant settings permissions. Among the ready-made roles that is the tenant administrator only. The exceptions in a quota template belong to whoever may edit templates, so the user operator can change those.
