# Sign-up and invites

Portal & Users → Sign-up & Invites. Once this is on, people open their own portal accounts through a link of yours, and you no longer have to add them one by one. Users can invite each other as well, with a reward for both.

**It is off at first.** Until you turn it on, the portal shows no way to sign up and the server refuses sign-ups.

## Three steps

1. [Set up email](#set-up-email), which sends the verification codes.
2. [Decide what new accounts get](#what-new-accounts-get). They need at least one limit.
3. Turn on Open sign-up and share the **sign-up link** at the top.

If something is missing, the page says what. Sign-up opens by itself once you have added it.

<Shot name="signup-settings" alt="The Settings tab of Sign-up and Invites: switches on the left, the sign-up page as visitors see it on the right">

1. **Sign-up link**: which tenant this is and whether people can sign up. The icon copies it.
2. **Open sign-up**: the main switch.
3. **Starting credit**: what every new account gets.
4. **What visitors see**: the picture follows every change.

</Shot>

Changes take effect at once. There is nothing to save.

## The link decides who can sign up

| Address | Sign in | Sign up |
| --- | --- | --- |
| `/manage/portal` | Users of every tenant | Nobody, and the page does not offer it |
| `/manage/portal?tenant=name` | Users of every tenant | When this tenant has opened sign-up; the account belongs to it |
| `/manage/portal?tenant=name&invite=code` | Same | Same, straight on the sign-up page with the code filled in |

People **never choose a tenant** and never see the others. You do not have to put links together either; the ones you copy on the page are right.

A mistyped link, or one of a tenant that has not opened sign-up, shows the ordinary sign-in page.

## Set up email

Codes are sent from a mailbox of yours. Any mail service will do.

<Shot name="signup-mail" alt="The Email tab: the mail service on the left, the email people receive on the right">

1. **Mail service**: choose one and the server, port and encryption are filled in. If yours is not listed, choose Other.
2. **Password**: most services want an app password or an API key, not your login password. It is never shown again after you save.
3. **From address**: verify its domain with the mail service first, or your emails will be refused.
4. **Send test email**: send one to yourself. Email counts as set up once it gets through.
5. **What people receive**: in the language they were using at the time.

</Shot>

::: tip Test again after a change
A new server, password or from address makes the earlier test void. Send another test email to keep sign-up open.
:::

| Mail service | Username | Password |
| --- | --- | --- |
| Resend | `resend` | an API key |
| QQ Mail, NetEase 163 Mail | the full email address | the authorization code from the mailbox settings |
| Tencent Exmail | the full email address | a client password |
| Alibaba Cloud DirectMail | the sender address | the SMTP password set for it in the console |
| Gmail | the full email address | an app password |
| Brevo | the login shown in the console | an SMTP key |
| SendGrid | `apikey` | an API key |

**Nothing leaves your cloud server?** Many hosts block port 25, so use 465 or 587. If those are blocked as well, use Cloudflare, which goes over ordinary HTTPS.

### Send with Cloudflare

Choose Cloudflare at the top and fill in two things:

- **Account ID**: the long string on your domain's overview page in the Cloudflare dashboard.
- **API token**: create one that has only the Email Sending edit permission.

Enable sending for the domain in Cloudflare first. If the test says that your Cloudflare plan only sends to addresses verified in the account, upgrade the plan or use another service.

### The test email did not arrive

Look in the spam folder first. When sending fails, the page says why, with the mail service's own words below:

| It says | What to do |
| --- | --- |
| Cannot reach the mail server | Check the address and port; try 465 or 587 |
| Could not set up encryption | Use TLS with 465 and STARTTLS with 587 |
| Wrong username or password | Use an app password or an API key |
| The service refuses this from address | Verify the domain with the mail service |
| The server address points to a private network | Tenants can only use mail servers on the public internet; the system tenant can use any |

## What new accounts get

| Setting | What it does |
| --- | --- |
| Quota template | Which models they can use and how much per day, as for users you add yourself. See [quota templates](/en/admin/quota-templates) |
| Starting credit | The total they can spend before it stops. Added to the template's total, if it has one |
| Plans they can buy | What they can buy in the portal, once [top-ups](/en/admin/portal-settings#features-what-the-portal-has) are set up |
| Sign-ups per day | Stops at this number and resumes at midnight, which keeps bulk sign-ups out |

Every new account comes with an API key and works right away.

::: warning A template without limits and no starting credit
Anyone who signed up could go on forever, so sign-up stays closed. Choose a template with a limit, or set a starting credit.
:::

## What people fill in

- **Verify email**: on at first. Sends a 6-digit code that works for 10 minutes. When off, even a made-up address can sign up, so only do that on a private network.
- **Accepted email addresses**: any, only these, or all but these. Write domains such as `company.com`; subdomains are included.
- **Invite code**: optional, or required if you like. See [Invite codes](#invite-codes).

Passwords need at least 12 characters with an upper-case letter, a lower-case letter and a symbol, the same as for users you add.

## Invite codes

Turn on Invite codes under Invite rules, and the sign-up page gets a field for one. A valid code gives credit by your rules. People **may leave the field empty**; to let in only people you know, turn on Invite code required as well.

There are two kinds:

| | Users' own | Yours |
| --- | --- | --- |
| Where it comes from | Every user has one, on the Invite page of the portal | You make it under Invite codes |
| Who gets something | The new user and the inviter, by the [invite rules](#invite-rules) | The new user, as you set when making it |
| Uses and expiry | Any number of times, for good | Up to you |
| Can it be turned off | Yes | Yes, and deleted |

To use only your own codes, turn off Users can invite others. Users' codes stop working and the Invite page leaves the portal. Turn it on again and everybody has the same code as before.

## Invite rules

They say **who gets what, and when** for every person a user brings. Click a set to use it; a changed number counts at once.

<Shot name="signup-rules" alt="The Invite rules tab: sets of rules on the left, the portal's Invite page as users see it on the right">

1. **Two switches**: whether there are invite codes, and whether users can invite others.
2. **Choose a set**: the one marked Recommended is what you start with.
3. **Change the numbers**: only those this set needs.
4. **What users see in the portal**: the same sentence, following every change. Below it is the most one invite can give away.

</Shot>

Five sets are ready to use, and every number can be changed:

| Set | New user | Inviter |
| --- | --- | --- |
| Reward once they use it (recommended) | $5 on sign-up | $5 once the new user has used $1 |
| Both get credit | $5 on sign-up | $5 as soon as the new user signs up |
| New users only | $5 on sign-up | Nothing |
| Reward after payment | $5 on sign-up | $5 after the new user's first payment; needs [top-ups](/en/admin/portal-settings#features-what-the-portal-has) |
| Just a pass | Nothing | Nothing; it only records who invited whom |

::: tip Why wait until they use it
When inviters are rewarded on sign-up, some people open piles of accounts to farm credit for themselves. Waiting until a new user has really used a little makes that pointless.
:::

### Build your own

Click Advanced. A set is a few lines of who, when and what, plus two caps:

- **People rewarded per inviter** and **Total per inviter**: once reached, the inviter gets no more. New users still get theirs. Leave them empty for no cap.
- Restore default brings a ready-made set back to how it came.
- Copy as new keeps several sets around, each with a name.

### When rewards arrive

- By themselves; nobody has to claim anything. They raise the **total** budget.
- Spending and first payments are checked every minute. The amounts are the ones users see in the portal, with [rates](/en/admin/quota-templates) applied.
- New rules only count for people who sign up **from then on**. What was promised before is still given, even after you turn invite codes off.
- An account without a total budget has nothing to add to. It gets nothing, and the records say so.
- While the inviter's or the new user's account is disabled, the reward waits and comes once it is enabled again.

## Codes of your own

For a group chat, an event, or one per person.

<Shot name="signup-invite-new" alt="The dialog for new invite codes">

1. **Random or your own**: random codes suit one per person, and you can create many at once. A code of your own is easy to remember and good for a group.
2. **Uses per code**: leave it empty for no limit.
3. **What it gives**: choose one of the invite rules and change the amount, for these codes only. Pass only gives no credit.
4. **Expires**: after that the code no longer works. People who already signed up are not affected.

</Shot>

The easiest thing to share is the **invite link**. It opens the sign-up page with the code filled in and shows what it gives.

<Shot name="signup-invites" alt="The list of invite codes">

1. **Whose codes**: yours or the users'.
2. **How often it was used**: click the number to see who used it.
3. **Copy invite link**: send it to the person. Next to it are edit, turn off and delete.

</Shot>

- You can turn a code back on, but you **cannot undo a deletion**. Neither affects people who signed up already or the credit they got.
- Of a user's own code you can change the note and turn it off or on, not delete it. Its owner is told in the portal when it is off.
- When new accounts have no total budget, there is nothing to add credit to. The page warns you, and setting a starting credit solves it.
- One email address can use a code only once.

## Who signed up

Sign-ups lists everybody's email, the code they used and who invited them. Search by email or code. Open a row to see who each reward is for and how far it is; one that was not given says why.

They also appear under Portal Users with their email as the username. Disable them, add quota or reset the password as for anybody else; see [Add a portal user](/en/admin/portal-users).

## How people sign up

<Shot name="signup-portal" alt="The sign-up page of the portal, first step: email">

1. **Email**: they will sign in with it.
2. **Send code**: they type the 6 digits from the email, and the page moves on by itself.
3. **Sign in**: for people who have an account already.

</Shot>

<Shot name="signup-portal-details" alt="The second step of sign-up: a password and an invite code">

1. **Password**: the small line below says what is still missing, and turns into a tick.
2. **Invite code**: already filled in for people who came through an invite link. When it is valid, it says what they get.
3. **Create account**: they are signed in and the credit is there at once.

</Shot>

If people forget their password, for now you reset it under Portal Users.

### How users invite others

On the Invite page of the portal. It has the rules, their own code and link, how many people came and how far each of them is.

<Shot name="signup-portal-invites" alt="The Invite page of the portal">

1. **Invite code**: one tap copies it.
2. **The rules and the link**: what both sides get, as you set it in the console. One tap copies the link too, and phones can share it directly.
3. **Friends who joined**: email addresses are masked. Each line says how much is missing or what arrived.

</Shot>

## Keeping abuse out

These are always on and need no setup:

- One address gets a new code at most once a minute and 10 times a day. Five wrong tries void a code.
- Too many tries from one place in a short time have to wait.
- Sign-ups per day, which you can change above, is 100 at first.
- Inviters are rewarded once the new user has used $1, unless you change the rules.

If that is not enough, set caps in the invite rules, turn on Invite code required, or accept only a few well-known mail domains.

## Several tenants

Each tenant has its own switches, credit, invite rules, codes, sign-ups and mailbox, and sees nothing of the others.

This page belongs to the tenant chosen at the top right, and the sign-up link changes with it. A code of tenant A does not work with the link of tenant B.

Usernames and email addresses exist once per server: one address cannot open an account with two tenants.

## Who can change this page

Whoever can change [portal users](/en/admin/portal-users): `end_users.read` to look and `end_users.write` to change. Among the ready-made roles those are the tenant administrator and the user operator.
