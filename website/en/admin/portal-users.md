# Add a portal user

A portal user is somebody who uses the gateway. Each has one account with as many API keys as needed, all sharing one quota.

## Create one

1. Portal & Users → Portal Users → New portal user.
2. Enter a **display name**. An empty username and password are generated.
3. Pick a [quota template](/en/admin/quota-templates). Without one there is no limit, or set the quota by hand below.
4. Save.

The dialog shows the portal address, the username, the password and a first API key. **The password and the key are shown only once.**

Press Copy invitation and send the whole text; the address is in it. The person chooses a new password on the first sign-in.

![Portal users](../../../docs/images/readme-showcase/portal-accounts.png)

## They only want a key

Create a portal user all the same and send only the key. They can open `/manage/key` and paste it to see its usage without signing in.

With one account per person, a lost key is simply replaced, and usage and quota stay with the person.

## What they get in the portal

Portal features in the person's menu lists every feature, whether they get it, and what decides it. Change it in the [portal settings](/en/admin/portal-settings) for everybody, or in their [quota template](/en/admin/quota-templates).

## Disable, release, delete

| Action | Effect |
| --- | --- |
| **Disable** | They cannot sign in, and all their keys stop at once. You can enable them again at any time |
| **Upstream freeze** | Not your doing: an upstream refused a request over content safety, and the gateway stopped their use of **that upstream only**. The others keep working. Read the reason, then release it by hand |
| **Delete** | Cannot be undone, and their keys are disabled too |

How many refusals cause a freeze is set under Portal Users → Upstream freezes. 0 only records them.

## They forgot their password

Choose Reset password in the list. A new random one is generated; the old one and every signed-in device stop working.

## A key leaked

Open Manage API Keys, find the key and press Rotate key. The old one stops at once; send them the new one. They can do this in the portal themselves.

## Give them more in this period

Reset account quota clears what was used in the periods you pick, and they can go on. Request logs do not change, and every reset is recorded with who did it.

To give them more for good, change the quota template, or set a quota on the account.
