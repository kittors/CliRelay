# Connect upstreams

CliRelay has no models of its own. Claude, ChatGPT, Gemini and others give the answers; they are called **upstreams**. Connect one, and the gateway has something to work with.

What you have decides where you go:

| You have | Go to | Examples |
| --- | --- | --- |
| **a subscription** you pay monthly | AI Accounts | Claude Pro / Max, ChatGPT Plus / Pro / Team, Google, SuperGrok, Kimi, Qwen |
| **an API key** you pay by use | AI Providers | OpenRouter, Bedrock, Vertex, vendor APIs, anything that speaks the OpenAI API |

## With a subscription

<Shot name="accounts" alt="The AI Accounts page, one card per account">

1. **Where it is**: Upstream Access → AI Accounts in the menu.
2. **Add AI account**: press it.

</Shot>

### Sign in, and it is connected

<Shot name="account-add" alt="The Add AI account dialog, signing in to Codex with the browser">

1. **Choose a vendor** you have a subscription with.
2. **Sign in**: their page opens. Sign in and allow access.
3. **A page that does not open is expected**: copy the whole address from the address bar.
4. **Paste it here.** That finishes it, and the account appears in the list.

</Shot>

Qwen and Kimi are simpler: open their page and type the code you are shown.

### You already have a credential

<Shot name="account-import" alt="Importing an account with a refresh token">

1. **Switch to importing**: some vendors call it a refresh token, some a session key.
2. **Paste it**: one per line, several at once if you like.
3. **Import**: available once something is pasted.
4. **Auth files**: if what you have is a JSON file, go here.

</Shot>

::: warning A credential is the account
Whoever holds it can use it. Only take them from your own accounts, never let somebody else fetch them for you, and do not post them in a chat.
:::

### Once it is connected

<Shot name="account-card" alt="The card of one AI account">

1. **Plan**: Pro, Max or something else.
2. **Days left** on the subscription. It changes colour when it is about to end.
3. **Success rate**: a sudden drop usually means trouble with this account.
4. **What is left**: the percentage, and how long until it comes back.
5. **More actions**: if the sign-in expired, choose Re-authorize.

</Shot>

## With an API key

<Shot name="providers" alt="The AI Providers page with the types in a row at the top">

1. **Where it is**: Upstream Access → AI Providers.
2. **Choose a type**: look for your vendor in this row. If it is not there, take the last one, OpenAI compatible providers.
3. **New**.

</Shot>

With OpenRouter as an example:

<Shot name="provider-new" alt="Adding an OpenAI-compatible provider">

1. **Name**: whatever you recognise.
2. **Base URL**: from the vendor's documentation, usually ending in `/v1`.
3. **API key**: the one the vendor gave you.
4. **Create**: everything else can wait.

</Shot>

Custom headers, model lists, model aliases and proxies are in the same form when you need them.

## Check that it works

<Shot name="model-plaza" alt="The Model Plaza">

1. **Model Plaza**: the new models show up here.
2. **The model name**: this is what goes into your tools.

</Shot>

Two more ways to be sure:

1. Channel Groups → Simulate a request shows which account would serve a model. Nothing is sent and nothing is spent. See [Channel groups and scheduling](/en/admin/routing#why-did-it-go-there).
2. Send a real request and look at it in Request Logs.

## A fixed way out for an account

Some accounts have to go online from a fixed place. Create a proxy under Outbound Proxies, then choose it on the account or provider.

<Shot name="proxies" alt="The Outbound Proxies page">

1. **New proxy**: address, port, username and password.
2. **Is it working**: you see here when it breaks. Requests through it then fail at once instead of hanging, and it is checked in the background until it works again.

</Shot>

## What is supported

| Upstream | How |
| --- | --- |
| Anthropic Claude | sign-in, session key, API key |
| OpenAI Codex | sign-in, refresh token, API key |
| Google Gemini | Gemini CLI sign-in, API key |
| Antigravity | sign-in, refresh token |
| xAI Grok | sign-in, SSO cookie |
| Qwen, Kimi | device code |
| iFlow | sign-in, cookie |
| Vertex AI | service account JSON, API key |
| AWS Bedrock | API key or SigV4 |
| OpenCode Go, ClinePass, Ollama Cloud, Command Code | API key |
| anything that speaks the OpenAI API | API key |
