# Portal settings

Portal & Users → Portal Settings decides what the portal has for **everybody**, how it looks and what notice it carries. To give a group, one person or one key different features, see [below](#only-for-some-people).

Two kinds of people see a portal: **portal users**, who sign in, and people who open the **key lookup** with a key. Features and Appearance have a set of their own for each. The switch below the tabs chooses which one you are setting up.

<Shot name="portal-settings" alt="The Portal Settings page: tabs on top, switches on the left, the portal as people see it on the right">

1. **Four tabs**: Features, Appearance, Notice and Addresses. Below them you switch between Portal users and Key lookup.
2. **Switches**: one per feature. They take effect as soon as you flip them; there is nothing to save.
3. **What people see**: the picture changes with the switches. Dashed boxes are what they do not see now.

</Shot>

## Appearance: how it looks

The Appearance tab has four choices. Each takes effect as soon as you choose. The key lookup has no My keys page, so it has one fewer. Portals that are already open change by themselves within a minute or two.

<Shot name="portal-look" alt="The Appearance tab: four groups of choices on the left, and the picture of the portal that follows them on the right">

1. **My keys**: cards are easy to recognize when there are few keys. A table, one key per row, makes many keys easy to compare.
2. **Spacing**: Compact fits more on one screen.
3. **Text size**: from small to extra large. Only the text changes, not the pictures or the spacing.
4. **Page width**: Wide and Full width are for large screens.
5. **See it at once**: the picture turns into what you chose.

</Shot>

Phones follow only the first choice and the text size. When a table does not fit, each key becomes a block of its own. Spacing always stays comfortable there, so that buttons are big enough to tap.

## Addresses to share

| Address | For |
| --- | --- |
| `/manage/portal?tenant=name` | this tenant's users, for signing in, and for signing up once you [open sign-up](/en/admin/registration) |
| `/manage/portal` | users of any tenant, for signing in only |
| `/manage/key` | people who only have a key |

The icons in the Addresses tab copy them. Switch to another tenant and the first address changes with it.

The older `/manage/apikey-lookup` and `/manage/apikey-usage` redirect here, so links you already sent keep working.

## Features: what the portal has

The switches are grouped by where people see them. A switch that needs another one stays folded away until you turn that one on.

The key lookup has fewer: no My keys, sensitive words, privacy masking or billing. When something is off on one side and still on for the other, a line below the switch says so.

**Their own use and balance**

| Feature | What people see | At first |
| --- | --- | --- |
| What they used today | Requests, tokens and money used today | on |
| How many requests are left | What is left of the limits on requests and tokens, and when they refill | on |
| How much money is left | What is left of the total budget and of the daily and monthly ones. When off, the tank shows no balance either | on |
| What each request cost | Amounts in the charts, by model and in the request log. Prices on the models page stay visible | on |

When one of these is off, the numbers never reach the person's browser; they are not merely hidden. All amounts people see are [after the billing rate](/en/admin/quota-templates#billing-rate).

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
| Set limits on their keys | They give each key limits within the account's own, per-model rules and [a rate](/en/use/portal#a-rate-for-a-key). When off, they can only rename a key and the limits are yours to set. Needs Manage their own keys | on |
| Key templates | They save a set of limits and a rate as a template that several keys share. Needs Set limits on their keys | off |

**Pages of their own**

| Feature | What people see | At first |
| --- | --- | --- |
| Available models | Which models they can use, the price of each and the rate it is charged at. Off only hides the page; the models still work | on |
| Guides | Step by step with pictures, how to use it on their own computer. The commands already contain their key. Choose which ones under [Guides](/en/admin/tutorials) | on |
| My sensitive words | They add sensitive words to their own requests. To give or withhold it for one person, use Content Moderation → Sensitive words | on |
| Privacy masking | What was masked in their own requests. Off only hides the record; masking goes on | on |
| Top up and renew | They buy a plan themselves. While something is still missing, the row says what | on |

## Only for some people

Features can differ for some people. The appearance cannot; it is the same for everybody on that side.

| For | Go to |
| --- | --- |
| everybody on one template | Portal features in the [quota template](/en/admin/quota-templates#portal-features) |
| one portal user | their row under Portal Users, <Icon name="more" /> → Portal settings |
| one key | Portal Users → Manage API Keys, Portal settings of that key |

When several are set, the narrowest one counts: **the key → the user → the quota template → this page**. Whatever is not set follows the level above, and keeps following it.

What you set for a key is for people who open `/manage/key` with it; what you leave alone follows the Key lookup side of this page. People signed in to the portal see the settings of the user.

<Shot name="portal-user-features" alt="The portal settings of one user: switches on the left, the portal as they see it on the right">

1. **What the rest follows**: here, the quota template they are on.
2. **Set here**: changed for this person only. Press the tag to follow along again.
3. **Why it is like this**: where you did not set it here, it says what did.
4. **The portal as they see it**: dashed boxes are not shown to them.

</Shot>

When somebody says a part of the portal is missing, look here as well: it shows what is off and what turned it off.

To tell everybody something, write an [announcement](/en/admin/announcements). The Notice tab says how many are showing now.

## Who can change this page

Whoever holds the tenant settings permissions. Among the ready-made roles that is the tenant administrator only. What is set in a quota template belongs to whoever may edit templates, and what is set for one user or key to whoever may edit portal users. The user operator can do both.
