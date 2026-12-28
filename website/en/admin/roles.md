# Admin members and roles

An admin member is somebody who can open `/manage`. Giving a person access takes two steps: **create them, pick a role.**

> People who only use the gateway do not belong here. Create a [portal user](/en/admin/portal-users) for them.

## Add an admin member

1. Open Admin & Tenants → Admin Members and create one.
2. Enter a username and a display name, and pick a role.
3. Send them the username and password. They choose their own password on the first sign-in.

The list only offers **roles you may assign**: ones whose permissions you hold yourself. A member without a role can sign in but open nothing, so at least one is required.

## Which role

| Role | For | Can | Cannot |
| --- | --- | --- | --- |
| **Tenant administrator** | whoever is in charge | do everything in the tenant, including roles | change platform settings |
| **User Operations** | whoever hands out keys and quotas | manage portal users, API keys and quota templates; see usage and the request list | touch upstream accounts, read request bodies |
| **Channel Maintenance** | whoever looks after upstreams | manage AI providers, AI accounts, models, channel groups and proxies, and test them | manage users or payments, take account credentials away |
| **Finance** | whoever handles payments | manage plans, orders and payment settings; see what was spent | change anything else |
| **Viewer** | managers, auditors | see dashboards, monitoring, usage and the request list | change anything, see credentials or request bodies |

Every tenant has these five. The program maintains them: when a later version adds something, they keep up by themselves. That is why they cannot be edited.

There is also the **platform administrator**, who runs all tenants and the system configuration. Only a platform administrator can assign it.

## None of them fits

On the closest one, choose Copy and adjust, then tick or untick a few entries. That beats starting from an empty list of dozens.

The copy is yours. Permissions added by later versions do not appear in it on their own.

## Think twice about these

Some permissions reach further than their name suggests. The editor says so next to them:

| Permission | What it means |
| --- | --- |
| Download account credentials | Upstream logins can be taken away and used elsewhere |
| See API keys in full | Shows every user's key, enough to spend their quota |
| Read request bodies | Shows what users sent and what models answered |
| Change AI providers | Can send requests to a different upstream address |
| Assign roles to members | Can hand out roles, up to the permissions they hold themselves |
| Reset member passwords | Resetting a password amounts to being able to sign in as that person |
| Delete audit logs | Can erase the record of who did what |

[Permission codes](/en/reference/permissions) lists them all, and which ready-made role holds which.

## When a change takes effect

At once. The person sees the new menu after reloading, and a permission that was taken away fails from their next action on.

## Who changed what

Audit Logs records who changed what, when and with what result: sign-ins, roles, accounts, keys and other sensitive actions.

## Upgrading from an older version

Versions after 28 December 2026 are stricter in two places:

- Seeing the list of AI accounts used to include downloading their credentials. That is now a permission of its own, Download account credentials.
- Seeing the list of API keys used to include the keys in full. That is now a permission of its own, See API keys in full.

On the upgrade, **roles that may already make changes receive the new permission automatically**, so nothing changes in daily work. Custom roles that could only look now really only look. Tick the permission if they need it.
