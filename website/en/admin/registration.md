# Sign-up and invites

Portal & Users → Sign-up & Invites. Once this is on, people open their own portal accounts and you no longer have to add them one by one.

**It is off at first.** Until you turn it on, the portal shows no way to sign up and the server refuses sign-ups.

## Three steps

1. [Set up email](#set-up-email), which sends the verification codes.
2. [Decide what new accounts get](#what-new-accounts-get). They need at least one limit.
3. Turn on Open sign-up and share the link.

If something is missing, the line below Open sign-up says what. Sign-up opens by itself once you have added it.

<Shot name="signup-settings" alt="The Settings tab of Sign-up and Invites: switches on the left, the sign-up page as visitors see it on the right">

1. **Four tabs**: Settings, Invite codes, Sign-ups and Email.
2. **Open sign-up**: the main switch. When it is on, the line below it is the link to share; the icon copies it.
3. **Invite codes**: whether the sign-up page has a field for them.
4. **Starting credit**: what every new account gets.
5. **What visitors see**: the picture follows every change.

</Shot>

Changes take effect at once. There is nothing to save.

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
- **Invite codes**: see below.

Passwords need at least 12 characters with an upper-case letter, a lower-case letter and a symbol, the same as for users you add.

## Invite codes

Turn on Invite codes under Settings first. People **may leave the field empty**. With a valid code they get extra credit on top.

To let in only people you know, turn on Invite code required as well.

<Shot name="signup-invite-new" alt="The dialog for new invite codes">

1. **Random or your own**: random codes suit one per person, and you can create many at once. A code of your own is easy to remember and good for a group.
2. **Reward**: added to the account on sign-up. 0 makes the code an entry pass only.
3. **Uses per code**: leave it empty for no limit.
4. **Expires**: after that the code no longer works. People who already signed up are not affected.

</Shot>

The easiest thing to share is the **invite link**. It opens the sign-up page with the code filled in and shows how much extra it gives.

<Shot name="signup-invites" alt="The list of invite codes">

1. **New invite code**.
2. **How often it was used**: click the number to see who used it.
3. **Copy invite link**: send it to the person. Next to it are edit, turn off and delete.

</Shot>

- You can turn a code back on, but you **cannot undo a deletion**. Neither affects people who signed up already or the credit they got.
- A new reward only counts for people who sign up from then on.
- The reward is added to the **total** budget. When new accounts have no total, there is nothing to add to; the page warns you, and setting a starting credit solves it.
- One email address can use a code only once.

## Who signed up

Sign-ups lists everybody's email, the code they used and the credit they got. Search by email or code.

They also appear under Portal Users with their email as the username. Disable them, add quota or reset the password as for anybody else; see [Add a portal user](/en/admin/portal-users).

## How people sign up

<Shot name="signup-portal" alt="The sign-up page of the portal, first step: email">

1. **Email**: they will sign in with it.
2. **Send code**: they type the 6 digits from the email, and the page moves on by itself.
3. **I have an account**: back to signing in.

</Shot>

<Shot name="signup-portal-details" alt="The second step of sign-up: a password and an invite code">

1. **Password**: fine once all four rules below are lit.
2. **Invite code**: already filled in for people who came through an invite link. When it is valid, the extra credit shows on the right.
3. **Create account**: they are signed in and the credit is there at once.

</Shot>

If people forget their password, for now you reset it under Portal Users.

## Keeping abuse out

These are always on and need no setup:

- One address gets a new code at most once a minute and 10 times a day. Five wrong tries void a code.
- Too many tries from one place in a short time have to wait.
- Sign-ups per day, which you can change above, is 100 at first.

If that is not enough, turn on Invite code required, or accept only a few well-known mail domains.

## Several tenants

Each tenant has its own switches, codes and mailbox, and they do not affect each other. The link of a tenant carries its name; copy it from below Open sign-up and it is right.

### Whose accounts the sign-in page opens

All tenants share the portal's sign-in page, and accounts opened from there **belong to the system tenant at first**. If your users are all in a business tenant:

1. Switch to that tenant at the top right and turn on Open sign-up.
2. Turn on Sign up from the portal's sign-in page below it.

The sign-in page then offers sign-up, too, and the new accounts belong to this tenant. Only one tenant can have it at a time; turning it on elsewhere takes it from the one before. Links you already handed out keep working.

Only the platform's administrators decide this (`platform.tenants.update`); a tenant's own administrator does not see it. Without it the tenant's link works just the same, there is only no button on the sign-in page.

## Who can change this page

Whoever can change [portal users](/en/admin/portal-users): `end_users.read` to look and `end_users.write` to change. Among the ready-made roles those are the tenant administrator and the user operator.
