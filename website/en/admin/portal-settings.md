# Portal settings

Portal & Users → Portal Settings decides what **every user** gets to see in the portal. Where some people should differ, change it in their [quota template](/en/admin/quota-templates#portal-features).

<Shot name="portal-settings" alt="The Portal Settings page: notice and switches on the left, the portal as people see it on the right">

1. **Notice**: one sentence that appears at the top of everybody's portal.
2. **Switches**: one per feature. They take effect as soon as you flip them; there is nothing to save.
3. **What people see**: the picture changes with the switches. Dashed boxes are what they do not see now.
4. **Addresses to share**: the icon copies them.

</Shot>

## Addresses to share

| Address | For |
| --- | --- |
| `/manage/portal` | people with a username and password |
| `/manage/key` | people who only have a key |

The older `/manage/apikey-lookup` and `/manage/apikey-usage` redirect here, so links you already sent keep working.

## Notice

Write a sentence and press Publish. It appears at the top of the portal and the key lookup page, folds to one line once somebody presses Got it, and opens again only when you change it. Take down removes it.

For a typo, tick Small correction, and people who pressed Got it are not shown it again.

## What the portal has

The switches are grouped by where people see them. A switch that needs another one stays folded away until you turn that one on.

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
| Manage their own keys | They create, change, rotate and delete their keys. When off, they can only look | on |

**Pages of their own**

| Feature | What people see | At first |
| --- | --- | --- |
| My sensitive words | They add sensitive words to their own requests. To give or withhold it for one person, use Content Moderation → Sensitive words | on |
| Privacy masking | What was masked in their own requests. Off only hides the record; masking goes on | on |
| Top up and renew | They buy a plan themselves. While something is still missing, the row says what | on |

## Why somebody does not see a feature

Portal & Users → Portal Users, then <Icon name="more" /> → Portal features in that person's row. It says line by line what they get:

<Shot name="portal-user-features" alt="The portal features of one user">

1. **Which template they are on**: a template may have turned something off.
2. **Why it is not shown**: anything that differs has its reason. Without a reason it follows this page.
3. **The portal as they see it**: dashed boxes are not shown to them.
4. **Where to change it**: the link takes you there.

</Shot>

## Who can change this page

Whoever holds the tenant settings permissions. Among the ready-made roles that is the tenant administrator only. The exceptions in a quota template belong to whoever may edit templates, so the user operator can change those.
