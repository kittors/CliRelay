# User portal and key lookup

This page is for people who **use** the gateway. You do not need to know anything about running it, only one of these:

| You have | Open | You see |
| --- | --- | --- |
| a username and password | `http://your-host/manage/portal` | everything: what is left, every request, your keys, available models, a guide |
| only a key | `http://your-host/manage/key` | what is left on that key and what it used, available models and a guide |

Ask whoever gave you the key what `your-host` is. The older addresses `/manage/apikey-lookup` and `/manage/apikey-usage` still work and take you to the new ones.

## Sign in

<Shot name="login-portal" alt="The sign-in page of the user portal">

1. **Username**: the one your administrator sent you.
2. **Password**: you choose your own on the first sign-in, at least 12 characters with an upper-case letter, a lower-case letter and a symbol.
3. **Only have a key**: go here and paste it.

</Shot>

No account yet? Ask your administrator for the **sign-up link**, or a friend for their **invite link**. Open it, enter your email, type the code you receive and choose a password. An invite link has the code filled in already and gives you extra credit.

A few wrong attempts in a row lock the sign-in for a while; the page says how long. If you forgot the password, ask your administrator to reset it.

## How much is left

This is the first thing you see. The water in the tank is what you have left.

<Shot name="portal-home" alt="The portal's first page: what is left on one side, service status on the other">

1. **What is left**: less water, less quota. The tank also says whether you will make it to the reset at your current pace.
2. **Another period**: 5 hours, today and this week are counted separately. Click to switch.
3. **Is it working**: a vendor that has trouble changes colour here. If this part is missing, your administrator has not turned it on.
4. **My keys**: all your keys are on this page.
5. **Three numbers**: what you used today, how many requests are left, and how much money is left.

</Shot>

Your administrator can choose not to show these numbers and the amounts below, so you may see less than in the picture.

With several limits set, **the first one you reach stops you**. This is when they come back:

| Period | Comes back |
| --- | --- |
| 5 hours | five hours after your first request |
| Today | the next day |
| This week | on Monday |
| This month | on the 1st |
| Total | never by itself |

On a phone it is the same, with the menu at the bottom:

<Phone alt="The portal's first page on a phone" />

## My keys

A key is the text your tools use to pay with your quota. **Use one per computer and per tool**: you can see their costs separately, and losing one means replacing only one.

<Shot name="portal-keys" alt="The My keys page, one card per key">

1. **New Key**: get another one. If the button is missing, your administrator manages the keys; ask them.
2. **The key**: only its first and last characters. The full key is shown once, when you create it, so copy it right away.
3. **More actions**: replace it or delete it.
4. **Address**: what your tools ask for next to the key.

</Shot>

More actions opens this:

<Shot name="portal-key-menu" alt="The menu of one key">

1. **Reset this Key quota**: this key has a limit of its own and reached it. This clears it, and the key goes on.
2. **Rotate key**: press it if the key may have leaked. The old one stops at once; put the new one into your tools.
3. **Delete**: you do not need it any more. Tools that use it stop working at once.

</Shot>

Forgot to copy a key? Nobody can show it in full again. Create a new one and delete the old one.

All keys share the quota of your account. Under Edit you can give one key a smaller limit, so that it cannot use up everything. If you can only rename it, your administrator sets the limits.

### A rate for a key

When somebody else uses one of your keys, you can decide what it is billed. Press Edit on the key and open Billing rate on the left:

<Shot name="portal-key-rate" alt="The billing rate of one key">

1. **Same as the account**: nothing to do. The key is billed like your account.
2. **A rate of its own**: counted from the list price, whatever the rate of your account is.
3. **The rate**: 0.8 is 20% off, 1.2 is 20% more. Below it, some models can have another one; By time, next to it, makes nights cheaper than days.
4. **An example**: what the key records for a request that costs $1.

</Shot>

The rate decides two things: the amounts that whoever holds the key sees, and how fast the key's own limits are used up. Your account keeps paying at the rate your administrator gave you. When the two differ, the key also says what your account was charged.

A change only affects later requests. If the setting is missing, your administrator sets limits and rates.

### Key templates

When several keys need the same limits and rate, save them as a template. Change the template later, and all keys on it change.

<Shot name="portal-key-templates" alt="Key templates below the keys">

1. **New template**: give it a name and fill in the limits, and a rate if you want one.
2. **A template**: the keys that use it are listed below.
3. **A key on a template**: the card says so. Choose the template under Settings when you create or edit a key.

</Shot>

When you delete a template, its keys keep the limits and the rate they had. If there are no Key templates on the page, your administrator has not turned them on.

## Every request

Requests has one line per call: the model, how long it took and what it cost.

<Shot name="portal-requests" alt="The Requests page with one request opened">

1. **Which days** to show.
2. **Open a line**: a receipt and the details appear below it.
3. **Request number**: send this to your administrator when you need help.
4. **Retries**: the first account failed and another one took over? You can see it here.

</Shot>

You will not find the text of your requests here. That is normal: the gateway does not store it by default.

## Which models you can use

<Shot name="portal-models" alt="The Models page">

1. **Models**: open this tab. The numbers are prices per million tokens, with the rate already included. The Rate column says which rate applies now.
2. **The model name**: click to copy it, and use it exactly as it is.

</Shot>

## Guide

If your administrator keeps it on, the menu has a Guide: step by step, with pictures of the real apps, how to use this on your own computer.

<Shot name="portal-guide" alt="The Guide page of the portal: ways to connect on top, the steps below">

1. **Choose a way to connect**: if you would rather not touch a configuration file, take the one with magpie.
2. **Your address and key**: with several keys, choose which one to use. The commands below follow, ready to copy.
3. **Steps**: press one to jump to it.

</Shot>

## Invite friends

When your administrator allows it, the portal has an Invite page with your own code and link. One tap copies them, and a phone can share them directly.

The page says what both of you get and how far each friend is. Rewards arrive by themselves and raise your total budget.

## When it does not work

Look for a red or yellow notice on the page, then check [Common questions](/en/help/faq). When you write to your administrator, include the **request number** and **roughly when** it happened.
