# Admin members and roles

An admin member is somebody who can open `/manage`. Giving a person access takes two steps: **create them, pick a role.**

<Shot name="members" alt="The Admin Members page: menu on the left, list on the right">

1. **Where it is**: Admin & Tenants → Admin Members in the menu.
2. **Add member**: press it to give somebody access.
3. **Role**: decides which pages they see and what they may change.
4. **Reset password**: the key icon, for when they forgot theirs.
5. **The switch**: turn it off and they cannot sign in. Turn it on again at any time.

</Shot>

> People who only use the gateway do not belong here. Create a [portal user](/en/admin/portal-users) for them.

## Add an admin member

<Shot name="member-new" alt="The Add member dialog">

1. **Username**: what they sign in with. Letters, digits and a few symbols.
2. **Initial password**: let it be generated. It is shown only once, so copy it for them; they choose their own on the first sign-in.
3. **Role**: each one says what it can do. Pick the closest to their job.
4. **Add member**: press it when you are done.

</Shot>

The list only offers **roles you may assign**: ones whose permissions you hold yourself. A member without a role can sign in but open nothing, so at least one is required.

## Which role

| Role | For | Can | Cannot |
| --- | --- | --- | --- |
| **Tenant administrator** | whoever is in charge | do everything in the tenant, including roles | change platform settings |
| **User Operations** | whoever hands out keys and quotas | manage portal users, API keys and quota templates; see usage and the request list | touch upstream accounts, read request bodies |
| **Channel Maintenance** | whoever looks after upstreams | manage AI providers, AI accounts, models, channel groups and proxies, and test them | manage users or payments, take account credentials away |
| **Finance** | whoever handles payments | manage plans, orders and payment settings; see what was spent | change anything else |
| **Viewer** | managers, auditors | see dashboards, monitoring, usage and the request list | change anything, see credentials or request bodies |

Not sure? Start with Viewer and change it later. A new role takes effect at once.

Every tenant has these five. The program maintains them: when a later version adds something, they keep up by themselves. That is why they cannot be edited.

There is also the **platform administrator**, who runs all tenants and the system configuration. Only a platform administrator can assign it.

## None of them fits

Do not start from an empty list of dozens. Copy the closest one and change a few entries. As an example, let us make a User Operations role that can also read request bodies.

**First**, open Admin Roles and copy the User Operations row:

<Shot name="roles" alt="The Admin Roles page with the five ready-made roles">

1. **Role**: what it can do is written under its name. Those marked as built-in cannot be edited.
2. **How many permissions** it has. A larger number can do more.
3. **Copy and adjust**: press it.

</Shot>

**Second**, give it a name:

<Shot name="role-copy" alt="The Copy and adjust dialog">

1. **Start from**: already chosen.
2. **Role name**: something people understand at a glance.
3. **Next**: go on to the permissions.

</Shot>

**Third**, tick or untick a few entries and save:

<Shot name="role-permissions" alt="The permissions of the new role, grouped by page">

1. **Already ticked**: came along from the role you copied.
2. **What to add**: tick Read request bodies. The orange text says what it means to grant it; read that first.
3. **Save permissions**: done. Go back to Admin Members and give the person this role.

</Shot>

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
