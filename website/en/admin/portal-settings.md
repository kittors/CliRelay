# Portal settings

Portal & Users → Portal Settings decides everything the people using your gateway get to see.

## Addresses to share

| Address | For |
| --- | --- |
| `/manage/portal` | people with a username and password |
| `/manage/key` | people who only have a key |

One click copies the full address. The older `/manage/apikey-lookup` and `/manage/apikey-usage` redirect here, so links you already sent keep working.

## Publish the service status

People then see whether each upstream works now and how the last 24 hours went. You can also publish the percentage each account pool has left.

They **never** see the names of accounts or channels, request counts or amounts. It is off by default.

## Notice

A sentence at the top of the portal and the key lookup page. It folds to one line once somebody presses Got it, and opens again only when you change it. Clear it to take it down.

For a typo, tick Small correction, and people who pressed Got it are not shown it again.

## Portal features

Who can use what, by quota template:

| Feature | Notes |
| --- | --- |
| Service status and account pools | Publish the service status above first |
| Codex quota resets | Whether Codex refilled quotas early, and when the next one is likely |
| Pool reset periods | How much of each pool goes every day and when it comes back |
| Manage their own keys | When off, they can look and copy, but not create, change, rotate or delete |
| Privacy masking records | What was masked in their own requests. Off only hides the record; masking goes on |
| Top up and renew | Set it up under Billing & Payments first |

Templates without a setting of their own follow Default, and so do users without a template.

Sensitive words are the exception: they are granted per account, under Content Moderation → Sensitive words.

## Who can change this page

Whoever holds the tenant settings permissions. Among the ready-made roles that is the tenant administrator only.
