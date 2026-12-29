# Tenants: create and hand over

A tenant is a separate space with accounts, keys, routing and data of its own. If it is only you, the default system tenant is enough and you can skip this page.

**Platform administrators** manage tenants under Admin & Tenants → Tenants.

<Shot name="tenants" alt="The Tenants page, one tenant per row">

1. **New tenant**: creates its first administrator as well.
2. **Admin username**: look here when somebody forgot theirs.
3. **What you can do**: switch to it, edit it, its administrators. The rest is behind <Icon name="more" />.

</Shot>

## Create one and hand it over

Fill in the name and the expiry date, then a username and a password for the administrator. After saving, this appears:

<Shot name="tenant-created" alt="The sign-in details shown after a tenant is created">

1. **Sign-in address**: what they open.
2. **Username**: they type exactly this. Upper or lower case does not matter; spaces around it do not belong.
3. **Password**: shown only once. They choose their own on the first sign-in.
4. **Copy all**: press it, paste it into a message.

</Shot>

::: warning The username is not the name of the tenant
They sign in with the **admin username**, not with the name of the tenant and not with their display name. Check that first when the page says "Incorrect username or password".
:::

## They cannot sign in, or somebody else takes over

Press Administrators in the row:

<Shot name="tenant-admins" alt="The administrator of one tenant">

1. **Sign-in address**: make sure this is what they open. The portal's address does not lead to the panel.
2. **Rename**: another username. They sign in with the new one from then on; whoever is signed in stays signed in.
3. **Set password**: type one, or leave it empty to have one generated. Every session of the account ends, and a lockout from wrong passwords is cleared.

</Shot>

When you set a password you can require a new one at the next sign-in. That is on by default.

## They change it themselves

After signing in, the avatar at the bottom left has both:

- **My account**: username and display name. A new username asks for the current password.
- **Change password**: at least 12 characters with an upper-case letter, a lower-case letter and a symbol.

## Suspended or expired

Admin members and portal users of the tenant can no longer sign in, and its keys stop working. The data stays, and everything returns after you resume or renew it.
