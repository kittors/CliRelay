# Who signs in where

CliRelay has three doors for three kinds of people. Decide which kind somebody is, and the rest is simple.

<Flow name="people" />

| You want them to… | You | They open | They get in with |
| --- | --- | --- | --- |
| run the gateway | create an **admin member** | `/manage` | username and password |
| use the gateway | create a **portal user** | `/manage/portal` | username and password (a separate one) |
| look up one key | just send the key | `/manage/key` | the key itself, no sign-in |

Somebody who does both gets one of each. The usernames may be the same; the passwords are separate.

## What the three doors look like

The wrong door is the most common reason why somebody cannot sign in: a panel account does not open the portal, and a portal account does not open the panel. The pictures tell them apart.

### The admin panel: `/manage`

<Shot name="login" alt="The sign-in box of the admin panel">

1. **Username**: the one created for you under Admin Members.
2. **Password**: you choose your own on the first sign-in.

</Shot>

### The user portal: `/manage/portal`

<Shot name="login-portal" alt="The sign-in page of the user portal">

1. **Username**: the one created for you under Portal Users.
2. **Password**: you choose your own on the first sign-in.
3. **Only have a key**: nobody gave you an account? This takes you to the page below.

</Shot>

### One key: `/manage/key`

<Shot name="login-key" alt="The page where you paste a key to see its usage">

1. **Paste the key**: the text that starts with `sk-`.
2. **Check usage**: that is all. No account and no sign-in.

</Shot>

## What decides what they can do

- **Admin members** depend on their **admin role**: which pages they open and what they change. [Five are ready to use](/en/admin/roles), so you rarely build one.
- **Portal users** depend on their **quota template**: how much they may use, and which models. See [Quota templates](/en/admin/quota-templates). What the portal shows them comes from the [portal settings](/en/admin/portal-settings), which can also be changed for one person.

The two never mix. Another template does not show a portal user anything of the panel, and another role does not give an admin member a single request.

## Platform and tenant administrators

- A **tenant** is a separate space with its own accounts, keys, routing and data. If it is only you, the default system tenant is enough.
- A **tenant administrator** runs everything in one tenant, including the roles of others.
- A **platform administrator** runs the whole platform: all tenants, the configuration, updates, menus and IP access control. The `admin` of a new installation is one.

Creating a tenant, handing over its account and changing its username or password: see [Tenants](/en/admin/tenants).

::: warning Keep at least two platform administrators
With only one, a lost password leaves nobody who can reset it. Add a second one under Admin Members and give it the platform administrator role.
:::

## When a tenant is suspended or expires

Its admin members and portal users can no longer sign in, and its keys stop working. The data stays, and everything returns after renewal.

## What the management key is

`remote-management.secret-key` in `config.yaml`, for scripts and older panels. It is almost as powerful as a platform administrator, but cannot manage tenants, members, roles, menus or audit logs.

You normally do not need it; leaving it empty turns it off. Never hand it out as an API key.
