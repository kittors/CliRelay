# Add a portal user

A portal user is somebody who uses the gateway. Each has one account with as many API keys as needed, all sharing one quota.

<Shot name="portal-users" alt="The Portal Users page: menu on the left, list on the right">

1. **Where it is**: Portal & Users → Portal Users in the menu.
2. **New portal user**: press it to add somebody.
3. **Source**: which quota template they are on.
4. **Quota usage**: how much is used, and how much is allowed. Orange means it is almost used up.
5. **What you can do with this person**: see usage, manage their keys, edit them. The rest is behind <Icon name="more" />.

</Shot>

## Create one

Press New portal user at the top right. One field is enough.

<Shot name="portal-user-new" alt="The New portal user dialog">

1. **Display name**: required. A real name or a team is fine.
2. **Username and password**: leave them empty and they are generated.
3. **Quota template**: pick one, and how much they may use is settled. Without one there is no limit. See [Quota templates](/en/admin/quota-templates).
4. **New portal user**: press it when you are done.

</Shot>

## Send it to them

After saving, this appears. Everything the person needs is in it.

<Shot name="portal-user-created" alt="The details shown after a user is created">

1. **Portal address**: they open it in a browser.
2. **Password**: shown only once. They choose their own on the first sign-in.
3. **Initial API key**: goes into Claude Code, Codex and other tools.
4. **Copy invitation**: press it and paste into a chat. All of the above is in the text.

</Shot>

::: warning Once closed, it is gone
The password and the key are shown only once. If you forgot to copy them, Reset password behind <Icon name="more" /> makes a new password, and Rotate key under Manage API Keys makes a new key.
:::

## They only want a key

Create a portal user all the same and send only the key. They open `/manage/key` and paste it to see its usage, without signing in.

With one account per person, a lost key is simply replaced, and usage and quota stay with the person.

## Changing something later

Press <Icon name="more" /> at the end of the person's row. The usual things are here:

<Shot name="portal-user-menu" alt="The menu of one portal user">

1. **Disable user**: they cannot sign in, and all their keys stop at once. You can enable them again at any time.
2. **Reset account quota**: they used up this period and need it now. This clears what was used, and they can go on. Request logs do not change, and every reset is recorded with who did it.
3. **Upstream freezes**: an upstream refused a request of theirs. Read the reason and release it here.
4. **Portal settings**: what they see and can do in the portal. You can change it for this person only.
5. **Reset password**: they forgot it. A new one is generated; the old one and every signed-in device stop working.

</Shot>

- **To give them more for good**, do not keep resetting. Give them another [quota template](/en/admin/quota-templates), or set a quota on the account.
- **To add an amount once**, press Add under Total in the Spending row of their account and enter how much more they get. Total is an overall limit that includes what is already used: enter 100 there for somebody who has used $120 and they stop the moment you save. Add 100 instead, and $100 goes on top of the limit they have now, with what that leaves them written right there. With a template, this amount comes on top of what the template gives.

<Shot name="portal-user-topup" alt="Editing the quota of one user, adding $50 to the total for spending">

1. **Add**: under Total in the Spending row.
2. **How much more**: enter only what you give on top. No need to work out the new total.
3. **What it comes to**: the new limit, what is used and what is left. If it looks right, press Save.

</Shot>

- **To give a discount or charge more**, set a [billing rate](/en/admin/quota-templates#billing-rate) on their account. For one key only, press the key icon, Manage API Keys, and click the figure in the Billing rate column of that key.
- **Delete** cannot be undone, and their keys are disabled too. If you are not sure, disable them first.

## A key leaked

Press the key icon in their row, Manage API Keys, find the key and press Rotate key. The old one stops at once; send them the new one. They can do this in the portal themselves.

## They say something is missing in the portal

Portal settings says, line by line, whether they get it and what decided it. You can change it right there, for this person only:

<Shot name="portal-user-features" alt="The portal settings of one user: switches on the left, the portal as they see it on the right">

1. **What the rest follows**: here, the quota template they are on.
2. **Set here**: changed for this person only. Press the tag to follow along again.
3. **Why it is like this**: a template may have turned something off, and it says so.
4. **The portal as they see it**: dashed boxes are what they do not see now.

</Shot>

For everybody, use the [portal settings](/en/admin/portal-settings); for people on the same template, the [quota template](/en/admin/quota-templates).

## What an upstream freeze is

Not your doing. An upstream refused a request of theirs over content safety, and the gateway stopped their use of **that upstream only**, so that your accounts do not suffer. The others keep working. Read the reason, then release it by hand.

How many refusals it takes is set under Portal Users → More settings → Upstream freezes. 0 only records them.
