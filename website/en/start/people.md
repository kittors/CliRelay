# Who signs in where

CliRelay has two separate sets of accounts. Decide which one a person needs, and the rest is simple.

| You want them to… | Create | Where | They open | They sign in with |
| --- | --- | --- | --- | --- |
| run the gateway | an **admin member** | Admin Members | `/manage` | username and password |
| use the gateway | a **portal user** | Portal Users | `/manage/portal` | username and password (a separate one) |
| use one key | nothing else | just send the key | `/manage/key` | paste the key, no sign-in |

Somebody who does both gets one of each. The usernames may be the same; the passwords are separate.

## What decides what they may do

```text
admin member ──▶ admin role      ──▶ which pages they see, what they may change
portal user  ──▶ quota template  ──▶ how much they may use, which models and channels
                              └──▶ which features the portal shows them
```

- An **admin role** is about what can be clicked in the panel. [Five are ready to use](/en/admin/roles), so you rarely tick anything yourself.
- A **quota template** is about how much of the gateway can be used. One user can have several keys, and all of them share one quota. See [Quota templates](/en/admin/quota-templates).

The two never mix. Another template does not show a portal user anything of the panel, and another role does not give an admin member a single request.

## Platform and tenant administrators

- A **tenant** is a separate space with its own accounts, keys, routing and data. If it is only you, the default system tenant is enough.
- A **tenant administrator** runs everything in one tenant, including the roles of others.
- A **platform administrator** runs the whole platform: all tenants, the configuration, updates, menus and IP access control. The `admin` of a new installation is one.

::: warning Keep at least two platform administrators
With only one, a lost password leaves nobody who can reset it. Add a second one under Admin Members and give it the platform administrator role.
:::

## When a tenant is suspended or expires

Its admin members and portal users can no longer sign in, and its keys stop working. The data stays, and everything returns after renewal.

## What the management key is

`remote-management.secret-key` in `config.yaml`, for scripts and older panels. It is almost as powerful as a platform administrator, but cannot manage tenants, members, roles, menus or audit logs.

You normally do not need it; leaving it empty turns it off. Never hand it out as an API key.
